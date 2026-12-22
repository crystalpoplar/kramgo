package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"strings"
	"time"
)

const (
	defaultOllamaBaseURL = "http://127.0.0.1:11434"
	defaultListenAddr    = "0.0.0.0:8080"
)

// Service exposes a local network HTTP API that proxies requests to a local Ollama instance.
type Service struct {
	OllamaBaseURL string
	ListenAddr    string
	Client        *http.Client
}

func NewService(ollamaBaseURL, listenAddr string) *Service {
	if ollamaBaseURL == "" {
		ollamaBaseURL = defaultOllamaBaseURL
	}
	if listenAddr == "" {
		listenAddr = defaultListenAddr
	}
	return &Service{
		OllamaBaseURL: ollamaBaseURL,
		ListenAddr:    listenAddr,
		Client: &http.Client{
			Timeout: 10 * time.Minute,
		},
	}
}

func (s *Service) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/health", s.handleHealth)
	mux.HandleFunc("/api/generate", s.handleGenerate)
	mux.HandleFunc("/api/chat", s.handleChat)
	mux.HandleFunc("/api/decisions", s.handleDecisions)
	mux.HandleFunc("/", s.handleRoot)
	return mux
}

type decisionRequest struct {
	Model   string            `json:"model"`
	Prompt  string            `json:"prompt"`
	Ask     string            `json:"ask"`
	Choices map[string]string `json:"choices,omitempty"`
}

type systemOneRequest struct {
	Model     string                       `json:"model"`
	State     string                       `json:"state"`
	Questions map[string]systemOneQuestion `json:"questions"`
}

type systemOneQuestion struct {
	Type         string            `json:"type"`
	Instructions string            `json:"instructions"`
	Criteria     map[string]string `json:"criteria,omitempty"`
}

type systemOneResponse struct {
	Model   string                     `json:"model"`
	Answers map[string]json.RawMessage `json:"answers"`
}

func (s *Service) ListenAndServe() error {
	server := &http.Server{
		Addr:         s.ListenAddr,
		Handler:      s.Handler(),
		ReadTimeout:  10 * time.Minute,
		WriteTimeout: 10 * time.Minute,
		IdleTimeout:  10 * time.Minute,
	}
	return server.ListenAndServe()
}

func (s *Service) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"status":"ok"}`))
}

func (s *Service) handleRoot(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"service":"kramgo","ollama":"` + s.OllamaBaseURL + `"}`))
}

func (s *Service) handleGenerate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if err := s.proxyOllamaRequest(w, r, "/api/generate", true); err != nil {
		log.Printf("proxy error endpoint=%s remote=%s err=%v", "/api/generate", r.RemoteAddr, err)
		http.Error(w, err.Error(), http.StatusBadGateway)
	}
}

func (s *Service) handleChat(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if err := s.proxyOllamaRequest(w, r, "/api/chat", true); err != nil {
		log.Printf("proxy error endpoint=%s remote=%s err=%v", "/api/chat", r.RemoteAddr, err)
		http.Error(w, err.Error(), http.StatusBadGateway)
	}
}

func (s *Service) handleDecisions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}

	defer r.Body.Close()
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, fmt.Sprintf("read request body: %v", err), http.StatusBadRequest)
		return
	}

	var req decisionRequest
	if err := json.Unmarshal(body, &req); err != nil {
		http.Error(w, fmt.Sprintf("invalid request body: %v", err), http.StatusBadRequest)
		return
	}

	if strings.TrimSpace(req.Model) == "" {
		http.Error(w, "model is required", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(req.Prompt) == "" {
		http.Error(w, "prompt is required", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(req.Ask) == "" {
		http.Error(w, "ask is required", http.StatusBadRequest)
		return
	}

	question := systemOneQuestion{
		Instructions: req.Ask,
	}
	if len(req.Choices) > 0 {
		question.Type = "choice"
		question.Criteria = req.Choices
	} else {
		question.Type = "noul"
	}

	upstreamReq := systemOneRequest{
		Model: req.Model,
		State: req.Prompt,
		Questions: map[string]systemOneQuestion{
			"decision": question,
		},
	}

	statusCode, contentType, upstreamBody, err := s.postJSONToOllama("/v1/systemone", upstreamReq)
	if err != nil {
		log.Printf("proxy error endpoint=%s remote=%s err=%v", "/v1/systemone", r.RemoteAddr, err)
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}

	if statusCode != http.StatusOK {
		if contentType != "" {
			w.Header().Set("Content-Type", contentType)
		}
		w.WriteHeader(statusCode)
		_, _ = w.Write(upstreamBody)
		return
	}

	normalized, err := normalizeSystemOneDecisionResponse(upstreamBody, len(req.Choices) > 0)
	if err != nil {
		log.Printf("proxy error endpoint=%s remote=%s err=%v", "/v1/systemone", r.RemoteAddr, err)
		http.Error(w, fmt.Sprintf("invalid systemone response: %v", err), http.StatusBadGateway)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(normalized)
}

func (s *Service) proxyOllamaRequest(w http.ResponseWriter, r *http.Request, path string, normalizeBody bool) error {
	started := time.Now()
	requestID := fmt.Sprintf("%d", started.UnixNano())
	log.Printf("proxy start id=%s endpoint=%s remote=%s", requestID, path, r.RemoteAddr)

	body, err := io.ReadAll(r.Body)
	if err != nil {
		return fmt.Errorf("read request body: %w", err)
	}
	defer r.Body.Close()

	streamRequested := false
	if normalizeBody {
		body, streamRequested, err = normalizeOllamaRequestBody(body)
		if err != nil {
			return fmt.Errorf("normalize request body: %w", err)
		}
	}
	log.Printf("proxy body id=%s endpoint=%s bytes=%d", requestID, path, len(body))

	url := strings.TrimRight(s.OllamaBaseURL, "/") + path
	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("build ollama request: %w", err)
	}

	req.Header = r.Header.Clone()
	req.Header.Set("Content-Type", "application/json")

	resp, err := s.Client.Do(req)
	if err != nil {
		log.Printf("proxy upstream fail id=%s endpoint=%s elapsed=%s err=%v", requestID, path, time.Since(started), err)
		return fmt.Errorf("call ollama: %w", err)
	}
	defer resp.Body.Close()

	for key, values := range resp.Header {
		for _, value := range values {
			w.Header().Add(key, value)
		}
	}
	if w.Header().Get("Content-Type") == "" {
		w.Header().Set("Content-Type", "application/json")
	}
	w.WriteHeader(resp.StatusCode)

	if streamRequested {
		bytesWritten, err := streamResponseBody(w, resp.Body)
		if err != nil {
			log.Printf("proxy stream fail id=%s endpoint=%s status=%d elapsed=%s err=%v", requestID, path, resp.StatusCode, time.Since(started), err)
			return fmt.Errorf("stream response: %w", err)
		}
		log.Printf("proxy success id=%s endpoint=%s status=%d response_bytes=%d streamed=true elapsed=%s", requestID, path, resp.StatusCode, bytesWritten, time.Since(started))
		return nil
	}

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("read ollama response: %w", err)
	}

	_, err = w.Write(respBody)
	if err != nil {
		log.Printf("proxy write fail id=%s endpoint=%s status=%d elapsed=%s err=%v", requestID, path, resp.StatusCode, time.Since(started), err)
		return fmt.Errorf("write response: %w", err)
	}

	log.Printf("proxy success id=%s endpoint=%s status=%d response_bytes=%d elapsed=%s", requestID, path, resp.StatusCode, len(respBody), time.Since(started))
	return nil
}

func normalizeOllamaRequestBody(body []byte) ([]byte, bool, error) {
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		return body, false, nil
	}

	streamRequested := false
	if streamVal, exists := payload["stream"]; exists {
		if streamBool, ok := streamVal.(bool); ok {
			streamRequested = streamBool
		}
	} else {
		payload["stream"] = false
	}

	updated, err := json.Marshal(payload)
	if err != nil {
		return nil, false, err
	}
	return updated, streamRequested, nil
}

func streamResponseBody(w http.ResponseWriter, body io.Reader) (int, error) {
	flusher, _ := w.(http.Flusher)
	buffer := make([]byte, 32*1024)
	total := 0

	for {
		readBytes, readErr := body.Read(buffer)
		if readBytes > 0 {
			written, writeErr := w.Write(buffer[:readBytes])
			total += written
			if writeErr != nil {
				return total, writeErr
			}
			if flusher != nil {
				flusher.Flush()
			}
		}

		if readErr != nil {
			if readErr == io.EOF {
				return total, nil
			}
			return total, readErr
		}
	}
}

func (s *Service) proxyJSONRequest(w http.ResponseWriter, r *http.Request, path string, payload any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal payload: %w", err)
	}

	resp, err := s.Client.Post(strings.TrimRight(s.OllamaBaseURL, "/")+path, "application/json", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("call ollama: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("read ollama response: %w", err)
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(resp.StatusCode)
	_, err = w.Write(respBody)
	if err != nil {
		return fmt.Errorf("write response: %w", err)
	}
	return nil
}

func (s *Service) postJSONToOllama(path string, payload any) (int, string, []byte, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return 0, "", nil, fmt.Errorf("marshal payload: %w", err)
	}

	url := strings.TrimRight(s.OllamaBaseURL, "/") + path
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return 0, "", nil, fmt.Errorf("build ollama request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := s.Client.Do(req)
	if err != nil {
		return 0, "", nil, fmt.Errorf("call ollama: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, "", nil, fmt.Errorf("read ollama response: %w", err)
	}

	return resp.StatusCode, resp.Header.Get("Content-Type"), respBody, nil
}

func normalizeSystemOneDecisionResponse(body []byte, multipleChoice bool) ([]byte, error) {
	var upstream systemOneResponse
	if err := json.Unmarshal(body, &upstream); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}

	rawAnswer, ok := upstream.Answers["decision"]
	if !ok {
		return nil, fmt.Errorf("missing answers.decision")
	}

	var answer map[string]any
	if err := json.Unmarshal(rawAnswer, &answer); err != nil {
		return nil, fmt.Errorf("decode decision answer: %w", err)
	}

	if multipleChoice {
		choice, ok := answer["choice"].(string)
		if !ok || strings.TrimSpace(choice) == "" {
			return nil, fmt.Errorf("missing choice")
		}

		certainty := certaintyFromAnswer(answer, choice)
		return json.Marshal(map[string]any{
			"choice":    choice,
			"certainty": certainty,
			"model":     upstream.Model,
			"provider":  "ollama",
		})
	}

	boolean, ok := readAnswerBoolean(answer)
	if !ok {
		return nil, fmt.Errorf("missing boolean answer")
	}

	selected := "false"
	if boolean {
		selected = "true"
	}
	certainty := certaintyFromAnswer(answer, selected)
	return json.Marshal(map[string]any{
		"boolean":   boolean,
		"certainty": certainty,
		"model":     upstream.Model,
		"provider":  "ollama",
	})
}

func readAnswerBoolean(answer map[string]any) (bool, bool) {
	if probability, ok := answer["noul"].(float64); ok {
		return probability >= 0.5, true
	}

	candidates := []string{"boolean", "bool", "value"}
	for _, key := range candidates {
		val, exists := answer[key]
		if !exists {
			continue
		}
		boolVal, ok := val.(bool)
		if ok {
			return boolVal, true
		}
	}
	return false, false
}

func certaintyFromAnswer(answer map[string]any, selectedKey string) int {
	if noul, ok := answer["noul"].(float64); ok {
		selectedProbability := noul
		if selectedKey == "false" {
			selectedProbability = 1 - noul
		}
		return clampCertainty(int(math.Round(selectedProbability * 100)))
	}

	probabilities, ok := answer["probabilities"].(map[string]any)
	if ok {
		if selected, ok := probabilities[selectedKey].(float64); ok {
			return clampCertainty(int(math.Round(selected * 100)))
		}
	}

	if confidence, ok := answer["confidence"].(float64); ok {
		return clampCertainty(int(math.Round(confidence * 100)))
	}

	return 0
}

func clampCertainty(certainty int) int {
	if certainty < 0 {
		return 0
	}
	if certainty > 100 {
		return 100
	}
	return certainty
}
