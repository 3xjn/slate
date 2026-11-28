package embed

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestGeminiTasksAndNormalization(t *testing.T) {
	tasks := make(chan string, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-goog-api-key") != "test-gemini" {
			t.Error("missing Gemini authentication")
		}
		var input struct{ Requests []geminiRequest }
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil || len(input.Requests) != 1 {
			t.Errorf("invalid request: %+v (%v)", input, err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		embedRequest := input.Requests[0]
		tasks <- embedRequest.TaskType
		if embedRequest.Model != "models/"+geminiModel || embedRequest.Size != geminiSize ||
			embedRequest.Content.Parts[0]["text"] != "sample" {
			t.Errorf("invalid Gemini parameters: %+v", embedRequest)
		}
		vector := make([]float32, geminiSize)
		vector[0], vector[1] = 3, 4
		json.NewEncoder(w).Encode(map[string]any{"embeddings": []map[string]any{{"values": vector}}})
	}))
	defer server.Close()
	t.Setenv("SWATCH_EMBED_URL", "")
	t.Setenv("GEMINI_API_KEY", "test-gemini")
	transport := server.Client().Transport
	httpClient := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != geminiURL {
			t.Errorf("wrong Gemini endpoint: %s", req.URL)
		}
		clone := req.Clone(req.Context())
		clone.URL.Scheme = "http"
		clone.URL.Host = server.Listener.Addr().String()
		return transport.RoundTrip(clone)
	})}
	client, err := FromEnv(httpClient, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if client == nil {
		t.Fatal("Gemini client was not selected")
	}
	for _, query := range []bool{false, true} {
		result, err := client.Embed(context.Background(), []string{"sample"}, query)
		if err != nil {
			t.Fatal(err)
		}
		if got := result[0]; len(got) != geminiSize || got[0] != 0.6 || got[1] != 0.8 {
			t.Fatalf("unexpected embedding: %v", got)
		}
	}
	if got := []string{<-tasks, <-tasks}; !slices.Equal(got, []string{"RETRIEVAL_DOCUMENT", "RETRIEVAL_QUERY"}) {
		t.Fatalf("unexpected tasks: %v", got)
	}
}

func TestOpenAIProvider(t *testing.T) {
	t.Setenv("SWATCH_EMBED_URL", "")
	t.Setenv("GEMINI_API_KEY", "")
	t.Setenv("OPENAI_API_KEY", "test-openai")
	httpClient := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != openAIURL || req.Header.Get("Authorization") != "Bearer test-openai" {
			t.Error("wrong OpenAI endpoint or authentication")
		}
		var input struct {
			Model          string
			EncodingFormat string `json:"encoding_format"`
			Input          []string
		}
		if err := json.NewDecoder(req.Body).Decode(&input); err != nil || input.Model != openAIModel ||
			input.EncodingFormat != "float" || !slices.Equal(input.Input, []string{"chart"}) {
			t.Errorf("invalid OpenAI request: %+v (%v)", input, err)
		}
		body := `{"data":[{"index":0,"embedding":[2` + strings.Repeat(",0", 1535) + `]}]}`
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	client, err := FromEnv(httpClient, "", "")
	if err != nil || client == nil {
		t.Fatalf("could not select OpenAI: %v", err)
	}
	got, err := client.Embed(context.Background(), []string{"chart"}, true)
	if err != nil || len(got) != 1 || len(got[0]) != 1536 || got[0][0] != 1 {
		t.Fatalf("unexpected embedding: %v", err)
	}
}

func TestCustomOpenAICompatibleResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/embeddings" || r.Header.Get("Authorization") != "Bearer local-key" {
			t.Errorf("unexpected path or credentials: %s", r.URL.Path)
		}
		var input struct {
			Model string
			Input []string
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil || input.Model != "local-model" ||
			!slices.Equal(input.Input, []string{"a", "b"}) {
			t.Errorf("unexpected input: %+v (%v)", input, err)
		}
		w.Write([]byte(`{"data":[{"index":1,"embedding":[0,9]},{"index":0,"embedding":[2,0]}]}`))
	}))
	defer server.Close()
	t.Setenv("SWATCH_EMBED_API_KEY", "local-key")
	t.Setenv("OPENAI_API_KEY", "hosted-key")
	client, err := FromEnv(server.Client(), server.URL+"/v1", "local-model")
	if err != nil {
		t.Fatal(err)
	}
	got, err := client.Embed(context.Background(), []string{"a", "b"}, false)
	if err != nil || len(got) != 2 || !slices.Equal(got[0], []float32{1, 0}) || !slices.Equal(got[1], []float32{0, 1}) {
		t.Fatalf("unexpected response: %v (%v)", got, err)
	}
}
