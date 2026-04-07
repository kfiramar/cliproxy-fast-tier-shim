package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

var hopByHopHeaders = map[string]struct{}{
	"connection":          {},
	"keep-alive":          {},
	"proxy-authenticate":  {},
	"proxy-authorization": {},
	"te":                  {},
	"trailers":            {},
	"transfer-encoding":   {},
	"upgrade":             {},
	"host":                {},
}

type config struct {
	listenHost            string
	listenPort            int
	upstreamHost          string
	upstreamPort          int
	apiKeyFile            string
	fastTierToggleFile    string
	fastTierDefaultOn     bool
	fastTierPaths         map[string]struct{}
	fastTierModelPrefixes []string
}

func main() {
	cfg := loadConfig()
	addr := fmt.Sprintf("%s:%d", cfg.listenHost, cfg.listenPort)

	server := &http.Server{
		Addr:              addr,
		Handler:           &proxyHandler{cfg: cfg, client: &http.Client{Timeout: 10 * time.Minute}},
		ReadHeaderTimeout: 30 * time.Second,
	}

	log.Printf("[fast-tier-proxy] listening on %s, forwarding to %s:%d", addr, cfg.upstreamHost, cfg.upstreamPort)
	log.Fatal(server.ListenAndServe())
}

type proxyHandler struct {
	cfg    config
	client *http.Client
}

func (h *proxyHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "failed to read request body", http.StatusBadRequest)
		return
	}
	defer r.Body.Close()

	headers := cloneHeaders(r.Header)
	if apiKey := loadAPIKey(h.cfg.apiKeyFile); apiKey != "" && headers.Get("Authorization") == "" {
		headers.Set("Authorization", "Bearer "+apiKey)
	}

	if len(body) > 0 && methodAllowsBody(r.Method) {
		body = h.maybeInjectFastTier(r.URL.Path, headers.Get("Content-Type"), body)
		headers.Del("Transfer-Encoding")
		headers.Set("Content-Length", strconv.Itoa(len(body)))
	}

	upstreamURL := fmt.Sprintf("http://%s:%d%s", h.cfg.upstreamHost, h.cfg.upstreamPort, r.URL.RequestURI())
	upstreamReq, err := http.NewRequestWithContext(r.Context(), r.Method, upstreamURL, bytes.NewReader(body))
	if err != nil {
		http.Error(w, "failed to create upstream request", http.StatusInternalServerError)
		return
	}
	upstreamReq.Header = headers

	resp, err := h.client.Do(upstreamReq)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		http.Error(w, "failed to read upstream response", http.StatusBadGateway)
		return
	}

	copyResponseHeaders(w.Header(), resp.Header)
	w.Header().Set("Content-Length", strconv.Itoa(len(responseBody)))
	w.WriteHeader(resp.StatusCode)
	if len(responseBody) > 0 {
		_, _ = w.Write(responseBody)
	}

	log.Printf("[fast-tier-proxy] %q %d", fmt.Sprintf("%s %s %s", r.Method, r.URL.RequestURI(), r.Proto), resp.StatusCode)
}

func (h *proxyHandler) maybeInjectFastTier(path, contentType string, body []byte) []byte {
	if !fastTierEnabled(h.cfg.fastTierToggleFile, h.cfg.fastTierDefaultOn) {
		return body
	}

	normalizedPath := strings.SplitN(path, "?", 2)[0]
	if _, ok := h.cfg.fastTierPaths[normalizedPath]; !ok {
		return body
	}
	if !strings.Contains(strings.ToLower(contentType), "application/json") {
		return body
	}

	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		return body
	}

	model, ok := payload["model"].(string)
	if !ok {
		return body
	}
	model = strings.ToLower(model)

	matched := false
	for _, prefix := range h.cfg.fastTierModelPrefixes {
		if strings.HasPrefix(model, prefix) {
			matched = true
			break
		}
	}
	if !matched {
		return body
	}
	if _, exists := payload["service_tier"]; exists && payload["service_tier"] != nil {
		return body
	}

	payload["service_tier"] = "priority"
	log.Printf("[fast-tier-proxy] injected service_tier=priority for model=%s path=%s", model, normalizedPath)
	encoded, err := json.Marshal(payload)
	if err != nil {
		return body
	}
	return encoded
}

func loadConfig() config {
	return config{
		listenHost:            getEnv("LISTEN_HOST", "0.0.0.0"),
		listenPort:            getEnvInt("LISTEN_PORT", 8317),
		upstreamHost:          getEnv("UPSTREAM_HOST", "127.0.0.1"),
		upstreamPort:          getEnvInt("UPSTREAM_PORT", 8318),
		apiKeyFile:            getEnv("API_KEY_FILE", "~/.config/cliproxyapi/api-key.txt"),
		fastTierToggleFile:    getEnv("FAST_TIER_TOGGLE_FILE", "~/.config/cliproxyapi/fast-tier-mode"),
		fastTierDefaultOn:     getEnvBool("FAST_TIER_DEFAULT_ENABLED", true),
		fastTierPaths:         csvSet(getEnv("FAST_TIER_PATHS", "/v1/responses,/api/v1/responses")),
		fastTierModelPrefixes: csvListLower(getEnv("FAST_TIER_MODEL_PREFIXES", "gpt-,o1,o3,o4")),
	}
}

func methodAllowsBody(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch:
		return true
	default:
		return false
	}
}

func cloneHeaders(src http.Header) http.Header {
	clone := make(http.Header, len(src))
	for key, values := range src {
		if _, blocked := hopByHopHeaders[strings.ToLower(key)]; blocked {
			continue
		}
		copied := make([]string, len(values))
		copy(copied, values)
		clone[key] = copied
	}
	return clone
}

func copyResponseHeaders(dst, src http.Header) {
	for key, values := range src {
		lower := strings.ToLower(key)
		if _, blocked := hopByHopHeaders[lower]; blocked || lower == "content-length" {
			continue
		}
		for _, value := range values {
			dst.Add(key, value)
		}
	}
}

func loadAPIKey(path string) string {
	expanded := expandHome(path)
	content, err := os.ReadFile(expanded)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(content))
}

func fastTierEnabled(path string, defaultValue bool) bool {
	if path == "" {
		return defaultValue
	}

	content, err := os.ReadFile(expandHome(path))
	if err != nil {
		return defaultValue
	}

	switch normalizeToggleValue(string(content)) {
	case "on":
		return true
	case "off":
		return false
	default:
		return defaultValue
	}
}

func normalizeToggleValue(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "1", "true", "on", "enabled", "enable", "fast", "priority":
		return "on"
	case "0", "false", "off", "disabled", "disable", "normal", "default":
		return "off"
	default:
		return ""
	}
}

func expandHome(path string) string {
	if path == "" || path[0] != '~' {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	if path == "~" {
		return home
	}
	return filepath.Join(home, strings.TrimPrefix(path, "~/"))
}

func getEnvBool(key string, defaultValue bool) bool {
	value, ok := os.LookupEnv(key)
	if !ok {
		return defaultValue
	}

	switch normalizeToggleValue(value) {
	case "on":
		return true
	case "off":
		return false
	default:
		return defaultValue
	}
}

func csvSet(value string) map[string]struct{} {
	set := map[string]struct{}{}
	for _, item := range strings.Split(value, ",") {
		trimmed := strings.TrimSpace(item)
		if trimmed != "" {
			set[trimmed] = struct{}{}
		}
	}
	return set
}

func csvListLower(value string) []string {
	items := []string{}
	for _, item := range strings.Split(value, ",") {
		trimmed := strings.ToLower(strings.TrimSpace(item))
		if trimmed != "" {
			items = append(items, trimmed)
		}
	}
	return items
}

func getEnv(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}

func getEnvInt(name string, fallback int) int {
	value := os.Getenv(name)
	if value == "" {
		return fallback
	}
	parsed, err := strconv.Atoi(value)
	if err != nil {
		return fallback
	}
	return parsed
}
