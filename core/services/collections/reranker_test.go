package collections

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/config"
)

// modelCalls answers the embedding and the rerank calls of a search in memory
// and records each rerank call. The reranker reverses the order it was given.
type modelCalls struct {
	mu      sync.Mutex
	reranks []rerankCall
}

type rerankCall struct {
	Model     string   `json:"model"`
	Query     string   `json:"query"`
	Documents []string `json:"documents"`
	TopN      int      `json:"top_n"`
}

func (m *modelCalls) calls() []rerankCall {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]rerankCall(nil), m.reranks...)
}

func (m *modelCalls) client() *http.Client {
	answer := func(r *http.Request, body string) *http.Response {
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}},
			Body: io.NopCloser(strings.NewReader(body)), Request: r}
	}
	return &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if !strings.HasSuffix(r.URL.Path, "/rerank") {
			return answer(r, `{"data":[{"embedding":[1,0,0],"index":0}],"model":"embed","usage":{}}`), nil
		}
		var call rerankCall
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &call)
		m.mu.Lock()
		m.reranks = append(m.reranks, call)
		m.mu.Unlock()
		type result struct {
			Index int     `json:"index"`
			Score float32 `json:"relevance_score"`
		}
		var results []result
		for i := range call.Documents {
			results = append(results, result{Index: i, Score: float32(i+1) / 100})
		}
		out, _ := json.Marshal(map[string]any{"results": results})
		return answer(r, string(out)), nil
	})}
}

// newModelService is a service whose model calls go to calls.
func newModelService(calls *modelCalls) (*Service, *config.ApplicationConfig) {
	cfg := config.NewApplicationConfig()
	cfg.DataPath = GinkgoT().TempDir()
	cfg.Collections.EmbeddingModel = "embed"
	s, err := New(cfg, nil, WithHTTPClient(calls.client()))
	Expect(err).ToNot(HaveOccurred())
	DeferCleanup(s.Close)
	return s, cfg
}

func addText(s *Service, user, collection, name, text string) {
	if names, _ := s.ListForUser(user); !contains(names, collection) {
		Expect(s.CreateForUser(user, collection)).To(Succeed())
	}
	_, err := s.UploadForUser(context.Background(), user, collection, name, strings.NewReader(text))
	Expect(err).ToNot(HaveOccurred())
}

func contains(list []string, s string) bool {
	for _, l := range list {
		if l == s {
			return true
		}
	}
	return false
}

var _ = Describe("the reranker model of the collections", func() {
	ctx := context.Background()

	It("does not rerank a search when no reranker model is set", func() {
		calls := &modelCalls{}
		s, _ := newModelService(calls)
		addText(s, userA, "notes", "a.txt", "the plan is blue")
		res, err := s.SearchForUser(ctx, userA, "notes", "plan", 1)
		Expect(err).ToNot(HaveOccurred())
		Expect(res).To(HaveLen(1))
		Expect(calls.calls()).To(BeEmpty())
	})

	It("reranks each search with the model of the setting, and follows a change without a restart", func() {
		calls := &modelCalls{}
		s, cfg := newModelService(calls)
		addText(s, userA, "notes", "a.txt", "the plan is blue")
		addText(s, userA, "notes", "b.txt", "the roof is red")

		cfg.Collections.RerankerModel = "ranker"
		res, err := s.SearchForUser(ctx, userA, "notes", "plan", 1)
		Expect(err).ToNot(HaveOccurred())
		got := calls.calls()
		Expect(got).To(HaveLen(1))
		Expect(got[0].Model).To(Equal("ranker"))
		Expect(got[0].Query).To(Equal("plan"))
		Expect(got[0].Documents).To(HaveLen(2), "the reranker sees more passages than the search returns")
		// The fake reranker scores the last document highest.
		Expect(res).To(HaveLen(1))
		Expect(res[0].Content).To(Equal(got[0].Documents[1]))
		Expect(res[0].Similarity).To(BeNumerically("~", 0.02, 0.0001))

		cfg.Collections.RerankerModel = ""
		_, err = s.SearchForUser(ctx, userA, "notes", "plan", 1)
		Expect(err).ToNot(HaveOccurred())
		Expect(calls.calls()).To(HaveLen(1), "an emptied setting turns reranking off")
	})
})
