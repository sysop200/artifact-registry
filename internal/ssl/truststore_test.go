package ssl

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"strings"
	"testing"
	"time"

	"artifact-registry/internal/database"
)

func TestEnrichCertFromPEMClassifiesRolesAndSANs(t *testing.T) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Corp Root CA"},
		Issuer:                pkix.Name{CommonName: "Corp Root CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		DNSNames:              []string{"ca.corp.local"},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatalf("create cert: %v", err)
	}
	pemText := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))

	c := Certificate{PEM: pemText}
	enrichCertFromPEM(&c)
	if !c.IsCA || c.Role != "Root CA" {
		t.Errorf("expected Root CA (IsCA=true), got role=%q isCA=%v", c.Role, c.IsCA)
	}
	if len(c.DNSNames) != 1 || c.DNSNames[0] != "ca.corp.local" {
		t.Errorf("unexpected DNSNames: %+v", c.DNSNames)
	}
}

func TestImportFromHostRequiresHTTPClient(t *testing.T) {
	svc := &Service{db: &database.DB{Freeze: &database.FreezeGuard{}}}
	_, err := svc.ImportFromHost(context.Background(), "example.com:443")
	if err == nil || !strings.Contains(err.Error(), "Anti-SSRF httpClient") {
		t.Fatalf("expected error requiring Anti-SSRF httpClient, got %v", err)
	}
}
