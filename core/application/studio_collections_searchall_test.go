// SPDX-License-Identifier: MIT
package application

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/collections"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/pkg/system"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// rerankRecorder answers the embedding and the rerank calls of the
// collections in memory and keeps the documents of each rerank call. Its
// reranker scores the last document highest.
type rerankRecorder struct {
	mu    sync.Mutex
	calls [][]string
}

func (r *rerankRecorder) reranks() [][]string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([][]string(nil), r.calls...)
}

func (r *rerankRecorder) client() *http.Client {
	answer := func(req *http.Request, body string) *http.Response {
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}},
			Body: io.NopCloser(strings.NewReader(body)), Request: req}
	}
	return &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if !strings.HasSuffix(req.URL.Path, "/rerank") {
			return answer(req, `{"data":[{"embedding":[1,0,0],"index":0}],"model":"embed","usage":{}}`), nil
		}
		var call struct {
			Documents []string `json:"documents"`
		}
		raw, _ := io.ReadAll(req.Body)
		_ = json.Unmarshal(raw, &call)
		r.mu.Lock()
		r.calls = append(r.calls, call.Documents)
		r.mu.Unlock()
		type result struct {
			Index int     `json:"index"`
			Score float32 `json:"relevance_score"`
		}
		var results []result
		for i := range call.Documents {
			results = append(results, result{Index: i, Score: float32(i+1) / 100})
		}
		out, _ := json.Marshal(map[string]any{"results": results})
		return answer(req, string(out)), nil
	})}
}

// The search over several collections of the chats' collection adapter, on
// the real collections service and its chromem engine. Only the model calls
// are answered in memory.
var _ = Describe("the search of the studio collections adapter over several collections", func() {
	const (
		alice = "11111111-1111-4111-8111-111111111111"
		bob   = "22222222-2222-4222-8222-222222222222"
	)
	var (
		ctx   = context.Background()
		cfg   *config.ApplicationConfig
		col   studioCollections
		calls *rerankRecorder
	)

	collectionsOf := func(hits []studio.CollectionHit) []string {
		var out []string
		for _, h := range hits {
			out = append(out, h.Collection)
		}
		return out
	}

	BeforeEach(func() {
		appCtx, cancel := context.WithCancel(context.Background())
		DeferCleanup(cancel)
		state, err := system.GetSystemState(system.WithModelPath(GinkgoT().TempDir()), system.WithBackendPath(GinkgoT().TempDir()))
		Expect(err).NotTo(HaveOccurred())
		app, err := New(config.WithContext(appCtx), config.WithSystemState(state), config.DisableMetricsEndpoint,
			config.WithDisableStats(true))
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { Expect(app.Shutdown()).To(Succeed()) })

		cfg = config.NewApplicationConfig()
		cfg.DataPath = GinkgoT().TempDir()
		cfg.Collections.VectorEngine = "chromem"
		cfg.Collections.EmbeddingModel = "embed"
		calls = &rerankRecorder{}
		svc, err := collections.New(cfg, nil, collections.WithHTTPClient(calls.client()))
		Expect(err).NotTo(HaveOccurred())
		app.collectionsService.Store(svc)
		col = studioCollections{a: app}

		for user, texts := range map[string]map[string]string{
			alice: {"manuals": "Hold the reset button for ten seconds.", "notes": "The reset is planned for Monday.", "recipes": "Reset the oven timer first."},
			bob:   {"secrets": "Bob resets his password every week."},
		} {
			for name, text := range texts {
				Expect(svc.CreateForUser(user, name)).To(Succeed())
				Expect(col.Add(ctx, user, name, name+".md", text)).To(Succeed())
			}
		}
	})

	It("returns the best passages of all the named collections, each with its collection", func() {
		hits, err := col.SearchAll(ctx, alice, []string{"manuals", "notes", "recipes"}, "reset", 2)
		Expect(err).NotTo(HaveOccurred())
		Expect(collectionsOf(hits)).To(Equal([]string{"manuals", "notes"}), "without a reranker the collections are taken in turn")
		Expect(hits[0].Content).To(ContainSubstring("reset button"))
		Expect(calls.reranks()).To(BeEmpty())
	})

	It("reranks the candidates of all collections with one call", func() {
		cfg.Collections.RerankerModel = "ranker"
		hits, err := col.SearchAll(ctx, alice, []string{"manuals", "notes", "recipes"}, "reset", 2)
		Expect(err).NotTo(HaveOccurred())
		got := calls.reranks()
		Expect(got).To(HaveLen(1), "one rerank for the search, not one for each collection")
		Expect(got[0]).To(HaveLen(3))
		// The fake reranker prefers the last candidate, which is from recipes.
		Expect(collectionsOf(hits)).To(Equal([]string{"recipes", "notes"}))
		Expect(hits[0].Similarity).To(BeNumerically("~", 0.03, 0.0001))
	})

	It("searches a collection of another user for nobody", func() {
		hits, err := col.SearchAll(ctx, alice, []string{"manuals", "secrets"}, "reset", 5)
		Expect(err).NotTo(HaveOccurred())
		Expect(collectionsOf(hits)).To(Equal([]string{"manuals"}), "bob's collection is left out, alice's still answers")
		for _, h := range hits {
			Expect(h.Content).NotTo(ContainSubstring("Bob"))
		}
		_, err = col.SearchAll(ctx, alice, []string{"secrets", "nosuch"}, "reset", 5)
		Expect(err).To(MatchError(studio.ErrNoCollection))
	})

	It("searches one collection as the search of that collection does", func() {
		cfg.Collections.RerankerModel = "ranker"
		one, err := col.Search(ctx, alice, "manuals", "reset", 3)
		Expect(err).NotTo(HaveOccurred())
		all, err := col.SearchAll(ctx, alice, []string{"manuals"}, "reset", 3)
		Expect(err).NotTo(HaveOccurred())
		Expect(all).To(HaveLen(len(one)))
		Expect(all[0].Content).To(Equal(one[0].Content))
		Expect(all[0].Collection).To(Equal("manuals"))
		Expect(one[0].Collection).To(BeEmpty(), "the answer of a named search is unchanged")
	})
})
