package server

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"pkv/api/src/api"
	"pkv/api/src/repository/dpv"
	"pkv/api/src/repository/t"
	serverService "pkv/api/src/service/server"
	"strings"

	"github.com/julienschmidt/httprouter"
)

const maxDeployWebhookBodyBytes = 1 << 20 // 1 MiB

type deployRequestBody struct {
	Secret string `json:"secret"`
}

type deployResponse struct {
	Status  string `json:"status"`
	App     string `json:"app"`
	Service string `json:"service"`
	Queued  bool   `json:"queued,omitempty"`
}

// Deploy handles GitHub webhook / CI deploy triggers for hardcoded Docker services.
func (h *Handler) Deploy(w http.ResponseWriter, r *http.Request, urlParams httprouter.Params) {
	app := urlParams.ByName("app")
	serviceName, known := serverService.ResolveDeployService(app)
	if !known || dpv.ConfigInstance == nil {
		api.Error(w, r, t.Errorf("unknown deploy target"), http.StatusNotFound)
		return
	}

	secret := dpv.ConfigInstance.Deploy[app]
	if secret == "" {
		api.Error(w, r, t.Errorf("deploy secret is not configured"), http.StatusUnauthorized)
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, maxDeployWebhookBodyBytes+1))
	defer r.Body.Close()
	if err != nil {
		api.Error(w, r, t.Errorf("reading request body failed: %w", err), http.StatusBadRequest)
		return
	}
	if len(body) > maxDeployWebhookBodyBytes {
		api.Error(w, r, t.Errorf("request body too large"), http.StatusRequestEntityTooLarge)
		return
	}

	if !verifyDeployAuth(r, body, secret) {
		api.Error(w, r, t.Errorf("invalid deploy signature or secret"), http.StatusUnauthorized)
		return
	}

	if strings.EqualFold(r.Header.Get("X-GitHub-Event"), "ping") {
		api.SuccessJson(w, r, deployResponse{
			Status:  "pong",
			App:     app,
			Service: serviceName,
		})
		return
	}

	resolvedService, queued, err := h.service.TriggerDeploy(app)
	if err != nil {
		api.Error(w, r, err, http.StatusBadRequest)
		return
	}

	payload, err := json.Marshal(deployResponse{
		Status:  "accepted",
		App:     app,
		Service: resolvedService,
		Queued:  queued,
	})
	if err != nil {
		api.Error(w, r, t.Errorf("serialising response failed: %w", err), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	api.Success(w, r, payload)
}

func verifyDeployAuth(r *http.Request, body []byte, secret string) bool {
	if sig := r.Header.Get("X-Hub-Signature-256"); sig != "" {
		return verifyGitHubSignature256(sig, body, secret)
	}

	if auth := r.Header.Get("Authorization"); auth != "" {
		scheme, token, found := strings.Cut(auth, " ")
		if found && strings.EqualFold(scheme, "Bearer") {
			return subtle.ConstantTimeCompare([]byte(strings.TrimSpace(token)), []byte(secret)) == 1
		}
	}

	if token := r.Header.Get("X-Deploy-Secret"); token != "" {
		return subtle.ConstantTimeCompare([]byte(token), []byte(secret)) == 1
	}

	if len(body) > 0 {
		var item deployRequestBody
		if err := json.Unmarshal(body, &item); err == nil && item.Secret != "" {
			return subtle.ConstantTimeCompare([]byte(item.Secret), []byte(secret)) == 1
		}
	}

	return false
}

func verifyGitHubSignature256(headerValue string, body []byte, secret string) bool {
	prefix, hexSig, found := strings.Cut(headerValue, "=")
	if !found || !strings.EqualFold(prefix, "sha256") {
		return false
	}
	gotMAC, err := hex.DecodeString(strings.TrimSpace(hexSig))
	if err != nil || len(gotMAC) != sha256.Size {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	expectedMAC := mac.Sum(nil)
	return hmac.Equal(gotMAC, expectedMAC)
}
