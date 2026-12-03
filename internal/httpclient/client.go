package httpclient

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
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
		opts.UserAgent = "Artifact-Registry/1.1.1"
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
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ExpectContinueTimeout: 2 * time.Second,
	}
	c.transport = transport

	c.httpClient = &http.Client{
		Timeout:   opts.Timeout,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("stopped after 10 redirects")
			}
			// Не передаём Authorization на чужой хост при редиректе
			if len(via) > 0 && !strings.EqualFold(req.URL.Host, via[0].URL.Host) {
				req.Header.Del("Authorization")
			}
			return nil
		},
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
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, fmt.Errorf("invalid target address %q: %w", address, err)
		}

		// Если host уже IP-литерал — проверяем и подключаемся напрямую
		if parsed := net.ParseIP(host); parsed != nil {
			if err := c.ValidateIP(parsed); err != nil {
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

		var validIPs []net.IP
		for _, ipAddr := range ips {
			if err := c.ValidateIP(ipAddr.IP); err != nil {
				return nil, err
			}
			validIPs = append(validIPs, ipAddr.IP)
		}

		var lastErr error
		for _, ip := range validIPs {
			conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
			if dialErr == nil {
				return conn, nil
			}
			lastErr = dialErr
		}
		return nil, lastErr
	}
}
