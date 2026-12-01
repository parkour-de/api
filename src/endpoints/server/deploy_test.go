package server

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"pkv/api/src/repository/dpv"
	serverService "pkv/api/src/service/server"
	"sync/atomic"
	"testing"
	"time"

	"github.com/julienschmidt/httprouter"
)

func signGitHubPayload(secret string, payload []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(payload)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func setupDeployConfig(secret string) func() {
	prev := dpv.ConfigInstance
	cfg := &dpv.Config{}
	if secret != "" {
		cfg.Deploy = map[string]string{
			"welldone": secret,
		}
	}
	dpv.ConfigInstance = cfg
	return func() {
		dpv.ConfigInstance = prev
	}
}

func TestDeployEndpoint(t *testing.T) {
	const testSecret = "super-secret-webhook-token"

	t.Run("unknown target returns 404", func(t *testing.T) {
		defer setupDeployConfig(testSecret)()
		h := NewHandler(serverService.NewServiceWithRestartFn(func(string) error { return nil }))
		req := httptest.NewRequest(http.MethodPost, "/api/server/deploy/other", nil)
		rr := httptest.NewRecorder()
		h.Deploy(rr, req, httprouter.Params{{Key: "app", Value: "other"}})

		if rr.Code != http.StatusNotFound {
			t.Fatalf("expected 404, got %d", rr.Code)
		}
	})

	t.Run("missing configured secret fails closed with 401", func(t *testing.T) {
		defer setupDeployConfig("")()
		h := NewHandler(serverService.NewServiceWithRestartFn(func(string) error { return nil }))
		req := httptest.NewRequest(http.MethodPost, "/api/server/deploy/welldone", nil)
		rr := httptest.NewRecorder()
		h.Deploy(rr, req, httprouter.Params{{Key: "app", Value: "welldone"}})

		if rr.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401, got %d", rr.Code)
		}
	})

	t.Run("invalid bearer token returns 401", func(t *testing.T) {
		defer setupDeployConfig(testSecret)()
		h := NewHandler(serverService.NewServiceWithRestartFn(func(string) error { return nil }))
		req := httptest.NewRequest(http.MethodPost, "/api/server/deploy/welldone", nil)
		req.Header.Set("Authorization", "Bearer wrong")
		rr := httptest.NewRecorder()
		h.Deploy(rr, req, httprouter.Params{{Key: "app", Value: "welldone"}})

		if rr.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401, got %d", rr.Code)
		}
	})

	t.Run("valid bearer token triggers restart and returns 202", func(t *testing.T) {
		defer setupDeployConfig(testSecret)()
		var triggered atomic.Int32
		done := make(chan string, 1)
		h := NewHandler(serverService.NewServiceWithRestartFn(func(svc string) error {
			triggered.Add(1)
			done <- svc
			return nil
		}))

		req := httptest.NewRequest(http.MethodPost, "/api/server/deploy/welldone", nil)
		req.Header.Set("Authorization", "Bearer "+testSecret)
		rr := httptest.NewRecorder()
		h.Deploy(rr, req, httprouter.Params{{Key: "app", Value: "welldone"}})

		if rr.Code != http.StatusAccepted {
			t.Fatalf("expected 202, got %d (%s)", rr.Code, rr.Body.String())
		}

		var resp deployResponse
		if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode response failed: %v", err)
		}
		if resp.Status != "accepted" || resp.Service != "docker-welldone.service" {
			t.Fatalf("unexpected response: %+v", resp)
		}

		select {
		case svc := <-done:
			if svc != "docker-welldone.service" {
				t.Fatalf("unexpected service restarted: %s", svc)
			}
		case <-time.After(time.Second):
			t.Fatal("timed out waiting for async restart")
		}
	})

	t.Run("github hmac signature supports ping and deploy", func(t *testing.T) {
		defer setupDeployConfig(testSecret)()
		var triggered atomic.Int32
		h := NewHandler(serverService.NewServiceWithRestartFn(func(string) error {
			triggered.Add(1)
			return nil
		}))

		payload := []byte(`{"zen":"Keep it logically awesome."}`)
		pingReq := httptest.NewRequest(http.MethodPost, "/api/server/deploy/welldone", bytes.NewReader(payload))
		pingReq.Header.Set("X-GitHub-Event", "ping")
		pingReq.Header.Set("X-Hub-Signature-256", signGitHubPayload(testSecret, payload))
		pingRR := httptest.NewRecorder()
		h.Deploy(pingRR, pingReq, httprouter.Params{{Key: "app", Value: "welldone"}})

		if pingRR.Code != http.StatusOK {
			t.Fatalf("expected 200 for ping, got %d", pingRR.Code)
		}
		if triggered.Load() != 0 {
			t.Fatal("ping must not trigger a restart")
		}

		badSigReq := httptest.NewRequest(http.MethodPost, "/api/server/deploy/welldone", bytes.NewReader(payload))
		badSigReq.Header.Set("X-Hub-Signature-256", "sha256=deadbeef")
		badSigRR := httptest.NewRecorder()
		h.Deploy(badSigRR, badSigReq, httprouter.Params{{Key: "app", Value: "welldone"}})

		if badSigRR.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 for bad signature, got %d", badSigRR.Code)
		}
	})
}
