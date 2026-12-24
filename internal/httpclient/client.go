package httpclient

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

var (
	ErrSSRFBlocked    = errors.New("outbound request blocked by Anti-SSRF policy")
	ErrMetadataAccess = errors.New("access to cloud metadata endpoints is strictly prohibited")
)

// безусловно запрещённые адреса облачных метаданных (AWS/GCP/Azure/OpenStack/Yandex Cloud)
var alwaysBlockedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("169.254.169.254/32"),
	netip.MustParsePrefix("169.254.170.2/32"),
	netip.MustParsePrefix("100.100.100.200/32"),
	netip.MustParsePrefix("fd00:ec2::254/128"),
}

// CGNAT 100.64.0.0/10
var cgnatPrefix = netip.MustParsePrefix("100.64.0.0/10")

// Options задаёт параметры централизованного исходящего HTTP-клиента.
type Options struct {
	Timeout           time.Duration
	DialTimeout       time.Duration
	UserAgent         string
	AllowPrivateCIDRs []string
	AllowLoopback     bool
}

// ProxySettings задаёт настройки корпоративного исходящего HTTP/HTTPS прокси и динамического Anti-SSRF whitelist (ТЗ §4.7).
type ProxySettings struct {
	Enabled                 bool     `json:"enabled"`
	HTTPProxyURL            string   `json:"http_proxy_url,omitempty"`
	HTTPSProxyURL           string   `json:"https_proxy_url,omitempty"`
	NonProxyHosts           []string `json:"non_proxy_hosts,omitempty"`
	TimeoutSec              int      `json:"timeout_sec,omitempty"`
	AllowPrivateCIDRs       []string `json:"allow_private_cidrs,omitempty"`
	ConfigAllowPrivateCIDRs []string `json:"config_allow_private_cidrs,omitempty"`
	EnvHTTPProxy            string   `json:"env_http_proxy,omitempty"`
	EnvHTTPSProxy           string   `json:"env_https_proxy,omitempty"`
	EnvNoProxy              string   `json:"env_no_proxy,omitempty"`
}

// ReadEnvProxy возвращает значения системных переменных окружения прокси для процесса.
func ReadEnvProxy() (httpProxy, httpsProxy, noProxy string) {
	firstEnv := func(keys ...string) string {
		for _, k := range keys {
			if v, ok := os.LookupEnv(k); ok && strings.TrimSpace(v) != "" {
				return strings.TrimSpace(v)
			}
		}
		return ""
	}
	return firstEnv("HTTP_PROXY", "http_proxy"),
		firstEnv("HTTPS_PROXY", "https_proxy"),
		firstEnv("NO_PROXY", "no_proxy")
}

// ParseCIDRs валидирует и преобразует список IP-адресов и CIDR-подсетей в []netip.Prefix.
func ParseCIDRs(entries []string) ([]netip.Prefix, error) {
	var parsed []netip.Prefix
	for _, raw := range entries {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		if strings.Contains(raw, "/") {
			p, err := netip.ParsePrefix(raw)
			if err != nil {
				return nil, fmt.Errorf("некорректная CIDR-подсеть %q: %w", raw, err)
			}
			parsed = append(parsed, p.Masked())
		} else {
			addr, err := netip.ParseAddr(raw)
			if err != nil {
				return nil, fmt.Errorf("некорректный IP-адрес %q: %w", raw, err)
			}
			addr = addr.Unmap()
			parsed = append(parsed, netip.PrefixFrom(addr, addr.BitLen()))
		}
	}
	return parsed, nil
}

// Client оборачивает http.Client с защитой от SSRF (на уровне DialContext), кастомным SSL TrustStore и Outbound Proxy.
type Client struct {
	mu             sync.RWMutex
	httpClient     *http.Client
	downloadClient *http.Client
	transport      *http.Transport
	userAgent      string
	staticAllowed  []netip.Prefix
	dynamicAllowed []netip.Prefix
	allowLoop      bool
	proxyCfg       ProxySettings
}

// New создаёт централизованный outbound HTTP-клиент с Anti-SSRF.
func New(opts Options) (*Client, error) {
	if opts.Timeout <= 0 {
		opts.Timeout = 60 * time.Second
	}
	if opts.DialTimeout <= 0 {
		opts.DialTimeout = 15 * time.Second
	}
	if opts.UserAgent == "" {
		opts.UserAgent = "Artifact-Registry/1.1.4"
	}

	allowed, err := ParseCIDRs(opts.AllowPrivateCIDRs)
	if err != nil {
		return nil, fmt.Errorf("invalid allow_private_cidrs: %w", err)
	}

	c := &Client{
		userAgent:     opts.UserAgent,
		staticAllowed: allowed,
		allowLoop:     opts.AllowLoopback,
	}

	dialer := &net.Dialer{
		Timeout:   opts.DialTimeout,
		KeepAlive: 30 * time.Second,
	}

	transport := &http.Transport{
		Proxy:                 c.resolveProxy,
		DialContext:           c.safeDialContext(dialer),
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		MaxIdleConnsPerHost:   20,
		MaxConnsPerHost:       64,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		ExpectContinueTimeout: 2 * time.Second,
	}
	c.transport = transport

	checkRedirect := func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		// Не передаём Authorization на чужой хост при редиректе
		if len(via) > 0 && !strings.EqualFold(req.URL.Host, via[0].URL.Host) {
			req.Header.Del("Authorization")
		}
		return nil
	}

	c.httpClient = &http.Client{
		Timeout:       opts.Timeout,
		Transport:     transport,
		CheckRedirect: checkRedirect,
	}
	// downloadClient разделяет тот же защищённый transport (Anti-SSRF, TrustStore, Proxy, MaxConnsPerHost,
	// ResponseHeaderTimeout), но не имеет общего Timeout, чтобы не обрывать потоковую загрузку крупных пакетов.
	c.downloadClient = &http.Client{
		Timeout:       0,
		Transport:     transport,
		CheckRedirect: checkRedirect,
	}

	return c, nil
}

// Do выполняет исходящий HTTP-запрос с установкой User-Agent.
func (c *Client) Do(req *http.Request) (*http.Response, error) {
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", c.userAgent)
	}
	c.mu.RLock()
	hc := c.httpClient
	c.mu.RUnlock()
	return hc.Do(req)
}

// DoStream выполняет потоковую загрузку без глобального http.Client.Timeout (действуют ctx и ResponseHeaderTimeout).
func (c *Client) DoStream(req *http.Request) (*http.Response, error) {
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", c.userAgent)
	}
	c.mu.RLock()
	hc := c.downloadClient
	c.mu.RUnlock()
	return hc.Do(req)
}

// DoWithRedirectTrace выполняет исходящий HTTP-запрос и возвращает список промежуточных URL редиректов.
func (c *Client) DoWithRedirectTrace(req *http.Request, timeout time.Duration) (*http.Response, []string, error) {
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", c.userAgent)
	}
	var redirects []string
	var mu sync.Mutex

	c.mu.RLock()
	tr := c.transport
	effTimeout := c.httpClient.Timeout
	c.mu.RUnlock()
	if timeout > 0 && (effTimeout <= 0 || timeout < effTimeout) {
		effTimeout = timeout
	}

	hc := &http.Client{
		Timeout:   effTimeout,
		Transport: tr,
		CheckRedirect: func(nextReq *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("stopped after 10 redirects")
			}
			mu.Lock()
			redirects = append(redirects, nextReq.URL.String())
			mu.Unlock()
			if len(via) > 0 && !strings.EqualFold(nextReq.URL.Host, via[0].URL.Host) {
				nextReq.Header.Del("Authorization")
			}
			return nil
		},
	}
	resp, err := hc.Do(req)
	mu.Lock()
	trace := append([]string(nil), redirects...)
	mu.Unlock()
	return resp, trace, err
}

// DialContext устанавливает исходящее TCP-соединение с проверкой Anti-SSRF (в т.ч. для SMTP).
func (c *Client) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	return c.dialAddress(ctx, &net.Dialer{Timeout: 10 * time.Second}, network, address, false)
}

// SetRootCAs горячо обновляет SSL TrustStore для всех исходящих HTTPS-соединений.
func (c *Client) SetRootCAs(pool *x509.CertPool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.transport.TLSClientConfig == nil {
		c.transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	c.transport.TLSClientConfig.RootCAs = pool
	c.transport.CloseIdleConnections()
}

// SetProxyConfig обновляет настройки исходящего корпоративного HTTP/HTTPS-прокси и динамического Anti-SSRF whitelist на лету.
func (c *Client) SetProxyConfig(cfg ProxySettings) error {
	dynAllowed, err := ParseCIDRs(cfg.AllowPrivateCIDRs)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.proxyCfg = cfg
	c.dynamicAllowed = dynAllowed
	if cfg.TimeoutSec > 0 {
		c.httpClient.Timeout = time.Duration(cfg.TimeoutSec) * time.Second
	}
	c.transport.CloseIdleConnections()
	return nil
}

func (c *Client) resolveProxy(req *http.Request) (*url.URL, error) {
	c.mu.RLock()
	cfg := c.proxyCfg
	c.mu.RUnlock()

	if !cfg.Enabled {
		return http.ProxyFromEnvironment(req)
	}
	host := strings.ToLower(req.URL.Hostname())
	for _, nph := range cfg.NonProxyHosts {
		nph = strings.ToLower(strings.TrimSpace(nph))
		if nph == "" {
			continue
		}
		if nph == host || (strings.HasPrefix(nph, "*.") && strings.HasSuffix(host, nph[1:])) || strings.HasSuffix(host, "."+nph) {
			return nil, nil
		}
	}
	raw := cfg.HTTPProxyURL
	if strings.EqualFold(req.URL.Scheme, "https") && cfg.HTTPSProxyURL != "" {
		raw = cfg.HTTPSProxyURL
	}
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	return url.Parse(strings.TrimSpace(raw))
}

// ValidateIP проверяет, разрешено ли соединение с данным IP по политике Anti-SSRF.
func (c *Client) ValidateIP(ip net.IP) error {
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return fmt.Errorf("%w: invalid IP %v", ErrSSRFBlocked, ip)
	}
	addr = addr.Unmap()

	// 1. Облачные метаданные запрещены БЕЗУСЛОВНО (даже при наличии whitelist)
	for _, blocked := range alwaysBlockedPrefixes {
		if blocked.Contains(addr) {
			return fmt.Errorf("%w: %s", ErrMetadataAccess, addr)
		}
	}

	// 2. Проверяем явный whitelist (статический из config.yaml + динамический из Web UI/API)
	c.mu.RLock()
	matchedWhitelist := false
	for _, allow := range c.staticAllowed {
		if allow.Contains(addr) {
			matchedWhitelist = true
			break
		}
	}
	if !matchedWhitelist {
		for _, allow := range c.dynamicAllowed {
			if allow.Contains(addr) {
				matchedWhitelist = true
				break
			}
		}
	}
	c.mu.RUnlock()
	if matchedWhitelist {
		return nil
	}

	// 3. Loopback разрешён только если явно включён allowLoopback (для dev/E2E)
	if addr.IsLoopback() {
		if c.allowLoop {
			return nil
		}
		return fmt.Errorf("%w: loopback address %s", ErrSSRFBlocked, addr)
	}

	// 4. Запрещаем приватные, link-local, CGNAT, multicast и unspecified диапазоны
	if addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsMulticast() ||
		addr.IsUnspecified() ||
		cgnatPrefix.Contains(addr) {
		return fmt.Errorf("%w: restricted IP %s", ErrSSRFBlocked, addr)
	}

	return nil
}

func (c *Client) safeDialContext(dialer *net.Dialer) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		return c.dialAddress(ctx, dialer, network, address, c.isConfiguredProxyAddress(address))
	}
}

func (c *Client) dialAddress(ctx context.Context, dialer *net.Dialer, network, address string, allowPrivateConfiguredProxy bool) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, fmt.Errorf("invalid target address %q: %w", address, err)
	}

	validate := c.ValidateIP
	if allowPrivateConfiguredProxy {
		validate = validateNonMetadataIP
	}

	// Если host уже IP-литерал — проверяем и подключаемся напрямую
	if parsed := net.ParseIP(host); parsed != nil {
		if err := validate(parsed); err != nil {
			return nil, err
		}
		return dialer.DialContext(ctx, network, net.JoinHostPort(parsed.String(), port))
	}

	// Резолвим DNS и проверяем каждый IP до установки соединения (защита от DNS rebinding)
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, fmt.Errorf("resolve host %q: %w", host, err)
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("host %q resolved to no addresses", host)
	}

	var v4IPs, v6IPs []net.IP
	seen := make(map[string]struct{}, len(ips))
	for _, ipAddr := range ips {
		if err := validate(ipAddr.IP); err != nil {
			return nil, err
		}
		key := ipAddr.IP.String()
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		if ipAddr.IP.To4() != nil {
			v4IPs = append(v4IPs, ipAddr.IP)
		} else {
			v6IPs = append(v6IPs, ipAddr.IP)
		}
	}
	validIPs := append(v4IPs, v6IPs...)

	return dialValidatedIPs(ctx, dialer, network, port, validIPs)
}

func validateNonMetadataIP(ip net.IP) error {
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return fmt.Errorf("%w: invalid IP %v", ErrSSRFBlocked, ip)
	}
	addr = addr.Unmap()
	for _, blocked := range alwaysBlockedPrefixes {
		if blocked.Contains(addr) {
			return fmt.Errorf("%w: %s", ErrMetadataAccess, addr)
		}
	}
	return nil
}

func (c *Client) isConfiguredProxyAddress(address string) bool {
	c.mu.RLock()
	cfg := c.proxyCfg
	c.mu.RUnlock()

	var candidates []string
	if cfg.Enabled {
		candidates = append(candidates, cfg.HTTPProxyURL, cfg.HTTPSProxyURL)
	} else {
		envHTTP, envHTTPS, _ := ReadEnvProxy()
		candidates = append(candidates, envHTTP, envHTTPS)
	}
	for _, raw := range candidates {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" {
			continue
		}
		if strings.EqualFold(proxyHostPort(u), address) {
			return true
		}
	}
	return false
}

func proxyHostPort(u *url.URL) string {
	host := u.Hostname()
	port := u.Port()
	if port == "" {
		if strings.EqualFold(u.Scheme, "https") {
			port = "443"
		} else {
			port = "80"
		}
	}
	return net.JoinHostPort(host, port)
}

// NormalizeHostPort разбирает host, host:port или URL (например https://registry.npmjs.org) в пару (host, host:port).
func NormalizeHostPort(raw string, defaultPort string) (string, string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", "", errors.New("не указан адрес хоста")
	}
	if defaultPort == "" {
		defaultPort = "443"
	}
	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err != nil || strings.TrimSpace(u.Host) == "" {
			return "", "", fmt.Errorf("некорректный URL %q", raw)
		}
		s = u.Host
	} else if idx := strings.IndexByte(s, '/'); idx >= 0 {
		s = s[:idx]
	}

	if host, port, err := net.SplitHostPort(s); err == nil {
		if strings.TrimSpace(host) == "" {
			return "", "", fmt.Errorf("некорректный адрес %q", raw)
		}
		if strings.TrimSpace(port) == "" {
			port = defaultPort
		}
		return host, net.JoinHostPort(host, port), nil
	}

	host := strings.Trim(s, "[]")
	if host == "" {
		return "", "", fmt.Errorf("некорректный адрес %q", raw)
	}
	return host, net.JoinHostPort(host, defaultPort), nil
}

// TLSCheckResult содержит результат проверки доверия TLS для upstream-хоста и цепочку его сертификатов.
type TLSCheckResult struct {
	HostPort     string
	Trusted      bool
	ViaProxy     string
	VerifyError  string
	Certificates []*x509.Certificate
}

func (c *Client) currentRootCAs() *x509.CertPool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.transport != nil && c.transport.TLSClientConfig != nil {
		return c.transport.TLSClientConfig.RootCAs
	}
	return nil
}

func (c *Client) dialTargetAndHandshake(ctx context.Context, rawTarget string, verify bool) (certs []*x509.Certificate, hostPort, viaProxy string, tlsConnected bool, err error) {
	host, hostPort, err := NormalizeHostPort(rawTarget, "443")
	if err != nil {
		return nil, "", "", false, err
	}

	dialer := &net.Dialer{Timeout: 10 * time.Second}
	probeReq := &http.Request{URL: &url.URL{Scheme: "https", Host: hostPort}}
	proxyURL, err := c.resolveProxy(probeReq)
	if err != nil {
		return nil, hostPort, "", false, fmt.Errorf("разбор адреса прокси: %w", err)
	}

	var conn net.Conn
	if proxyURL != nil {
		viaProxy = proxyHostPort(proxyURL)
		conn, err = c.dialViaHTTPProxy(ctx, dialer, proxyURL, hostPort)
		if err != nil {
			return nil, hostPort, viaProxy, false, fmt.Errorf("подключение через прокси %s к %s: %w", viaProxy, hostPort, err)
		}
	} else {
		conn, err = c.dialAddress(ctx, dialer, "tcp", hostPort, false)
		if err != nil {
			return nil, hostPort, "", false, err
		}
	}
	defer func() { _ = conn.Close() }()

	tlsConn := tls.Client(conn, &tls.Config{
		ServerName:         host,
		RootCAs:            c.currentRootCAs(),
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: !verify,
	})
	defer func() { _ = tlsConn.Close() }()

	hsCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := tlsConn.HandshakeContext(hsCtx); err != nil {
		return nil, hostPort, viaProxy, true, err
	}

	certs = tlsConn.ConnectionState().PeerCertificates
	if len(certs) == 0 {
		return nil, hostPort, viaProxy, true, fmt.Errorf("сервер %s не предоставил сертификаты", hostPort)
	}
	return certs, hostPort, viaProxy, true, nil
}

// FetchPeerCertificates выполняет TLS handshake до указанного host:port/URL (через настроенный HTTP/HTTPS прокси при его наличии)
// и возвращает цепочку X.509 сертификатов сервера без проверки доверия к ним.
func (c *Client) FetchPeerCertificates(ctx context.Context, rawTarget string) ([]*x509.Certificate, string, error) {
	certs, hostPort, _, _, err := c.dialTargetAndHandshake(ctx, rawTarget, false)
	return certs, hostPort, err
}

// VerifyHostTLS проверяет доверие к TLS-цепочке указанного host:port/URL с использованием текущего TrustStore
// (и корпоративного прокси при наличии). При недоверенной цепочке дополнительно извлекает сертификаты сервера.
func (c *Client) VerifyHostTLS(ctx context.Context, rawTarget string) (*TLSCheckResult, error) {
	certs, hostPort, viaProxy, tcpOK, err := c.dialTargetAndHandshake(ctx, rawTarget, true)
	if err == nil {
		return &TLSCheckResult{
			HostPort:     hostPort,
			Trusted:      true,
			ViaProxy:     viaProxy,
			Certificates: certs,
		}, nil
	}

	res := &TLSCheckResult{
		HostPort:    hostPort,
		Trusted:     false,
		ViaProxy:    viaProxy,
		VerifyError: err.Error(),
	}
	// Если TCP/CONNECT удался, но проверка доверия TLS не прошла — снимаем цепочку для диагностики и импорта.
	if tcpOK {
		if unverifiedCerts, _, _, _, fetchErr := c.dialTargetAndHandshake(ctx, rawTarget, false); fetchErr == nil {
			res.Certificates = unverifiedCerts
		}
	}
	return res, nil
}

func (c *Client) dialViaHTTPProxy(ctx context.Context, dialer *net.Dialer, proxyURL *url.URL, targetHostPort string) (net.Conn, error) {
	proxyAddr := proxyHostPort(proxyURL)
	conn, err := c.dialAddress(ctx, dialer, "tcp", proxyAddr, true)
	if err != nil {
		return nil, err
	}
	closeOnErr := true
	defer func() {
		if closeOnErr {
			_ = conn.Close()
		}
	}()

	if strings.EqualFold(proxyURL.Scheme, "https") {
		c.mu.RLock()
		var rootCAs *x509.CertPool
		if c.transport != nil && c.transport.TLSClientConfig != nil {
			rootCAs = c.transport.TLSClientConfig.RootCAs
		}
		c.mu.RUnlock()
		pTLS := tls.Client(conn, &tls.Config{
			ServerName: proxyURL.Hostname(),
			RootCAs:    rootCAs,
		})
		if err := pTLS.HandshakeContext(ctx); err != nil {
			return nil, err
		}
		conn = pTLS
	}

	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	} else {
		_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	}

	var reqBuilder strings.Builder
	reqBuilder.WriteString("CONNECT ")
	reqBuilder.WriteString(targetHostPort)
	reqBuilder.WriteString(" HTTP/1.1\r\nHost: ")
	reqBuilder.WriteString(targetHostPort)
	reqBuilder.WriteString("\r\n")
	if proxyURL.User != nil {
		var userPass string
		u := proxyURL.User.Username()
		p, hasP := proxyURL.User.Password()
		if hasP {
			userPass = u + ":" + p
		} else {
			userPass = u
		}
		reqBuilder.WriteString("Proxy-Authorization: Basic ")
		reqBuilder.WriteString(base64.StdEncoding.EncodeToString([]byte(userPass)))
		reqBuilder.WriteString("\r\n")
	}
	reqBuilder.WriteString("\r\n")

	if _, err := conn.Write([]byte(reqBuilder.String())); err != nil {
		return nil, err
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil {
		return nil, err
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("CONNECT вернул HTTP %d %s", resp.StatusCode, resp.Status)
	}
	_ = conn.SetDeadline(time.Time{})

	if br.Buffered() > 0 {
		conn = &bufferedConn{Conn: conn, r: br}
	}
	closeOnErr = false
	return conn, nil
}

type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (b *bufferedConn) Read(p []byte) (int, error) {
	return b.r.Read(p)
}

// dialValidatedIPs реализует staggered Happy Eyeballs подключение по проверенным IP-адресам,
// чтобы один недоступный/blackholed IP в DNS-ротации CDN не вызывал 15-секундный таймаут.
func dialValidatedIPs(ctx context.Context, dialer *net.Dialer, network, port string, ips []net.IP) (net.Conn, error) {
	if len(ips) == 0 {
		return nil, errors.New("no valid IP addresses to dial")
	}
	if len(ips) == 1 {
		return dialer.DialContext(ctx, network, net.JoinHostPort(ips[0].String(), port))
	}

	timeout := dialer.Timeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	dialCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var (
		mu     sync.Mutex
		closed bool
	)
	winCh := make(chan net.Conn, 1)
	errCh := make(chan error, len(ips))

	startAttempt := func(ip net.IP) {
		target := net.JoinHostPort(ip.String(), port)
		go func() {
			conn, err := dialer.DialContext(dialCtx, network, target)
			if err != nil {
				errCh <- err
				return
			}
			mu.Lock()
			if closed {
				mu.Unlock()
				_ = conn.Close()
				return
			}
			closed = true
			mu.Unlock()
			winCh <- conn
			cancel()
		}()
	}

	const stagger = 250 * time.Millisecond
	timer := time.NewTimer(stagger)
	defer timer.Stop()

	nextIdx := 0
	completedErrs := 0
	var lastErr error

	startAttempt(ips[nextIdx])
	nextIdx++

	for completedErrs < len(ips) {
		if nextIdx >= len(ips) {
			timer.Stop()
		}
		select {
		case conn := <-winCh:
			return conn, nil
		case err := <-errCh:
			lastErr = err
			completedErrs++
			if nextIdx < len(ips) {
				startAttempt(ips[nextIdx])
				nextIdx++
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				timer.Reset(stagger)
			}
		case <-timer.C:
			if nextIdx < len(ips) {
				startAttempt(ips[nextIdx])
				nextIdx++
				timer.Reset(stagger)
			}
		case <-dialCtx.Done():
			mu.Lock()
			closed = true
			mu.Unlock()
			select {
			case conn := <-winCh:
				return conn, nil
			default:
			}
			if lastErr != nil {
				return nil, lastErr
			}
			return nil, dialCtx.Err()
		}
	}

	mu.Lock()
	closed = true
	mu.Unlock()
	select {
	case conn := <-winCh:
		return conn, nil
	default:
	}
	return nil, lastErr
}
