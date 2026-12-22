package app

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNewServiceUsesDefaults(t *testing.T) {
	service := NewService("", "")
	if service == nil {
		t.Fatal("NewService returned nil")
	}
	if service.OllamaBaseURL != "http://127.0.0.1:11434" {
		t.Fatalf("unexpected OllamaBaseURL: %q", service.OllamaBaseURL)
	}
	if service.ListenAddr != "0.0.0.0:8080" {
		t.Fatalf("unexpected ListenAddr: %q", service.ListenAddr)
	}
}

func TestGenerateEndpointForwardsToOllama(t *testing.T) {
	ollama := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/generate" {
			t.Fatalf("unexpected path: %q", r.URL.Path)
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatalf("ReadAll failed: %v", err)
		}
		payload := string(body)
		if !strings.Contains(payload, "\"prompt\":\"hello from the network\"") {
			t.Fatalf("request body missing prompt: %q", payload)
		}
		if !strings.Contains(payload, "\"stream\":false") {
			t.Fatalf("request body should disable streaming: %q", payload)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"model":"llama3.2","response":"hello back","done":true}`))
	}))
	defer ollama.Close()

	service := NewService(ollama.URL, "127.0.0.1:0")
	req := httptest.NewRequest(http.MethodPost, "/api/generate", strings.NewReader(`{"model":"llama3.2","prompt":"hello from the network"}`))
	res := httptest.NewRecorder()

	service.Handler().ServeHTTP(res, req)

	if res.Code != http.StatusOK {
		t.Fatalf("unexpected status: %d body=%s", res.Code, res.Body.String())
	}
	if !strings.Contains(res.Body.String(), "hello back") {
		t.Fatalf("unexpected body: %s", res.Body.String())
	}
}

func TestChatEndpointPreservesStreamTrue(t *testing.T) {
	ollama := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/chat" {
			t.Fatalf("unexpected path: %q", r.URL.Path)
		}

		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatalf("ReadAll failed: %v", err)
		}

		var payload map[string]any
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatalf("unmarshal request failed: %v", err)
		}

		stream, ok := payload["stream"].(bool)
		if !ok {
			t.Fatalf("stream should be a bool: %v", payload["stream"])
		}
		if !stream {
			t.Fatalf("stream=true should be preserved, payload=%s", string(body))
		}

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"model":"llama3.2","message":{"role":"assistant","content":"hello"},"done":true}`))
	}))
	defer ollama.Close()

	service := NewService(ollama.URL, "127.0.0.1:0")
	req := httptest.NewRequest(http.MethodPost, "/api/chat", strings.NewReader(`{"model":"llama3.2","messages":[{"role":"user","content":"hello"}],"stream":true}`))
	res := httptest.NewRecorder()

	service.Handler().ServeHTTP(res, req)

	if res.Code != http.StatusOK {
		t.Fatalf("unexpected status: %d body=%s", res.Code, res.Body.String())
	}
	if !strings.Contains(res.Body.String(), "hello") {
		t.Fatalf("unexpected body: %s", res.Body.String())
	}
}

func TestDecisionsEndpointYesNo(t *testing.T) {
	ollama := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/systemone" {
			t.Fatalf("unexpected path: %q", r.URL.Path)
		}
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatalf("decode request failed: %v", err)
		}

		if payload["state"] != "I was charged twice for my subscription, please return the extra $20." {
			t.Fatalf("state not forwarded: %v", payload["state"])
		}
		questions, ok := payload["questions"].(map[string]any)
		if !ok {
			t.Fatalf("questions missing or invalid: %v", payload["questions"])
		}
		decision, ok := questions["decision"].(map[string]any)
		if !ok {
			t.Fatalf("decision question missing: %v", questions["decision"])
		}
		if decision["type"] != "noul" {
			t.Fatalf("question type should be noul: %v", decision["type"])
		}
		if decision["instructions"] != "Is a refund being requested?" {
			t.Fatalf("instructions not forwarded: %v", decision["instructions"])
		}

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"model":"llama3.2","answers":{"decision":{"type":"noul","noul":0.97}}}`))
	}))
	defer ollama.Close()

	service := NewService(ollama.URL, "127.0.0.1:0")
	req := httptest.NewRequest(http.MethodPost, "/api/decisions", strings.NewReader(`{"model":"llama3.2","prompt":"I was charged twice for my subscription, please return the extra $20.","ask":"Is a refund being requested?"}`))
	res := httptest.NewRecorder()

	service.Handler().ServeHTTP(res, req)

	if res.Code != http.StatusOK {
		t.Fatalf("unexpected status: %d body=%s", res.Code, res.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
		t.Fatalf("unmarshal response failed: %v", err)
	}
	if body["boolean"] != true || body["certainty"] != float64(97) || body["model"] != "llama3.2" || body["provider"] != "ollama" {
		t.Fatalf("unexpected body: %s", res.Body.String())
	}
}

func TestDecisionsEndpointYesNoFalseProbability(t *testing.T) {
	ollama := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"model":"llama3.2","answers":{"decision":{"type":"noul","noul":0.12}}}`))
	}))
	defer ollama.Close()

	service := NewService(ollama.URL, "127.0.0.1:0")
	req := httptest.NewRequest(http.MethodPost, "/api/decisions", strings.NewReader(`{"model":"llama3.2","prompt":"test","ask":"question"}`))
	res := httptest.NewRecorder()

	service.Handler().ServeHTTP(res, req)

	if res.Code != http.StatusOK {
		t.Fatalf("unexpected status: %d body=%s", res.Code, res.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
		t.Fatalf("unmarshal response failed: %v", err)
	}
	if body["boolean"] != false || body["certainty"] != float64(88) {
		t.Fatalf("unexpected body: %s", res.Body.String())
	}
}

func TestDecisionsEndpointMultipleChoice(t *testing.T) {
	ollama := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/systemone" {
			t.Fatalf("unexpected path: %q", r.URL.Path)
		}
		var payload map[string]any
		err := json.NewDecoder(r.Body).Decode(&payload)
		if err != nil {
			t.Fatalf("decode request failed: %v", err)
		}

		questions, ok := payload["questions"].(map[string]any)
		if !ok {
			t.Fatalf("questions missing or invalid: %v", payload["questions"])
		}
		decision, ok := questions["decision"].(map[string]any)
		if !ok {
			t.Fatalf("decision question missing: %v", questions["decision"])
		}
		if decision["type"] != "choice" {
			t.Fatalf("question type should be choice: %v", decision["type"])
		}
		choices, ok := decision["criteria"].(map[string]any)
		if !ok {
			t.Fatalf("criteria missing or invalid: %v", decision["criteria"])
		}
		if choices["technical"] != "Software bugs, crashes, and errors" {
			t.Fatalf("criteria not forwarded: %v", choices)
		}

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"model":"llama3.2","answers":{"decision":{"type":"choice","choice":"technical","probabilities":{"billing":0.03,"technical":0.91,"general":0.06},"confidence":0.84}}}`))
	}))
	defer ollama.Close()

	service := NewService(ollama.URL, "127.0.0.1:0")
	req := httptest.NewRequest(http.MethodPost, "/api/decisions", strings.NewReader(`{"model":"llama3.2","prompt":"The app crashes every time I export a PDF.","ask":"Which team should handle this?","choices":{"billing":"Payments, invoices, and refunds","technical":"Software bugs, crashes, and errors","general":"Account questions or feedback"}}`))
	res := httptest.NewRecorder()

	service.Handler().ServeHTTP(res, req)

	if res.Code != http.StatusOK {
		t.Fatalf("unexpected status: %d body=%s", res.Code, res.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
		t.Fatalf("unmarshal response failed: %v", err)
	}
	if body["choice"] != "technical" || body["certainty"] != float64(91) || body["model"] != "llama3.2" || body["provider"] != "ollama" {
		t.Fatalf("unexpected body: %s", res.Body.String())
	}
}

func TestDecisionsEndpointPassesThroughUpstreamErrors(t *testing.T) {
	ollama := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/systemone" {
			t.Fatalf("unexpected path: %q", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"not found"}`))
	}))
	defer ollama.Close()

	service := NewService(ollama.URL, "127.0.0.1:0")
	req := httptest.NewRequest(http.MethodPost, "/api/decisions", strings.NewReader(`{"model":"llama3.2","prompt":"test","ask":"question"}`))
	res := httptest.NewRecorder()

	service.Handler().ServeHTTP(res, req)

	if res.Code != http.StatusNotFound {
		t.Fatalf("unexpected status: %d body=%s", res.Code, res.Body.String())
	}
	if strings.TrimSpace(res.Body.String()) != `{"error":"not found"}` {
		t.Fatalf("unexpected body: %s", res.Body.String())
	}
}

func TestDecisionsEndpointMissingAskReturnsBadRequest(t *testing.T) {
	ollama := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Fatal("ollama should not be called for invalid requests")
	}))
	defer ollama.Close()

	service := NewService(ollama.URL, "127.0.0.1:0")
	req := httptest.NewRequest(http.MethodPost, "/api/decisions", strings.NewReader(`{"model":"llama3.2","prompt":"The app crashes every time I export a PDF."}`))
	res := httptest.NewRecorder()

	service.Handler().ServeHTTP(res, req)

	if res.Code != http.StatusBadRequest {
		t.Fatalf("unexpected status: %d body=%s", res.Code, res.Body.String())
	}
}
