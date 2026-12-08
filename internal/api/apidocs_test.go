package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAutonomousAPIDocsNoExternalCDN(t *testing.T) {
	s := &Server{}

	reqHTML := httptest.NewRequest(http.MethodGet, "/api/docs", nil)
	recHTML := httptest.NewRecorder()
	s.handleAutonomousAPIDocs(recHTML, reqHTML)
	if recHTML.Code != http.StatusOK {
		t.Fatalf("/api/docs status = %d, want 200", recHTML.Code)
	}
	htmlBody := recHTML.Body.String()
	if strings.Contains(htmlBody, "unpkg.com") || strings.Contains(htmlBody, "https://") || strings.Contains(htmlBody, "http://") {
		t.Fatalf("/api/docs contains external URLs: %s", htmlBody)
	}
	if !strings.Contains(htmlBody, `src="/api/docs.js"`) {
		t.Fatalf("/api/docs missing local script reference /api/docs.js")
	}

	reqJS := httptest.NewRequest(http.MethodGet, "/api/docs.js", nil)
	recJS := httptest.NewRecorder()
	s.handleAutonomousAPIDocsJS(recJS, reqJS)
	if recJS.Code != http.StatusOK {
		t.Fatalf("/api/docs.js status = %d, want 200", recJS.Code)
	}
	jsBody := recJS.Body.String()
	if !strings.Contains(jsBody, "/api/openapi.json") {
		t.Fatalf("/api/docs.js missing /api/openapi.json fetch")
	}
}
