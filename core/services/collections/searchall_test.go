package collections

import (
	"context"
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	lagi "github.com/mudler/LocalAI/core/services/collections/backend"
)

func passages(collection string, contents ...string) []Passage {
	var out []Passage
	for _, c := range contents {
		out = append(out, Passage{Collection: collection, SearchResult: lagi.SearchResult{Content: c, Similarity: 0.5}})
	}
	return out
}

func contentsOf(ps []Passage) []string {
	var out []string
	for _, p := range ps {
		out = append(out, p.Collection+":"+p.Content)
	}
	return out
}

var _ = Describe("a search over several collections", func() {
	ctx := context.Background()

	Context("without a reranker", func() {
		It("takes the passages of the collections in turn, by their rank", func() {
			calls := &modelCalls{}
			s, _ := newModelService(calls)
			got, err := s.Merge(ctx, "q", [][]Passage{
				passages("a", "a1", "a2", "a3"), passages("b", "b1"), nil, passages("c", "c1", "c2"),
			}, 5)
			Expect(err).ToNot(HaveOccurred())
			Expect(contentsOf(got)).To(Equal([]string{"a:a1", "b:b1", "c:c1", "a:a2", "c:c2"}))
			Expect(calls.calls()).To(BeEmpty())
		})

		It("asks each collection for as many passages as the answer holds", func() {
			s, _ := newModelService(&modelCalls{})
			Expect(s.CandidatesPerCollection(5, 13)).To(Equal(5))
		})
	})

	Context("with a reranker", func() {
		It("orders the candidates of all collections with one rerank call", func() {
			calls := &modelCalls{}
			s, cfg := newModelService(calls)
			cfg.Collections.RerankerModel = "ranker"
			got, err := s.Merge(ctx, "q", [][]Passage{passages("a", "a1", "a2"), passages("b", "b1")}, 2)
			Expect(err).ToNot(HaveOccurred())
			seen := calls.calls()
			Expect(seen).To(HaveLen(1))
			Expect(seen[0].Model).To(Equal("ranker"))
			Expect(seen[0].Documents).To(Equal([]string{"a1", "b1", "a2"}))
			Expect(seen[0].TopN).To(Equal(2))
			// The fake reranker scores the last document highest.
			Expect(contentsOf(got)).To(Equal([]string{"a:a2", "b:b1"}))
			Expect(got[0].Similarity).To(BeNumerically("~", 0.03, 0.0001), "the similarity is the reranker's score")
		})

		It("bounds the candidates of the rerank call, however many collections there are", func() {
			calls := &modelCalls{}
			s, cfg := newModelService(calls)
			cfg.Collections.RerankerModel = "ranker"
			Expect(s.CandidatesPerCollection(5, 2)).To(Equal(20), "widened four times, as one collection is")
			Expect(s.CandidatesPerCollection(5, 13)).To(Equal(6), "13 collections share the bound of 80")
			Expect(s.CandidatesPerCollection(5, 200)).To(Equal(1), "every collection still gives its best passage")

			var lists [][]Passage
			for i := range 200 {
				lists = append(lists, passages(fmt.Sprintf("c%d", i), "x"))
			}
			_, err := s.Merge(ctx, "q", lists, 5)
			Expect(err).ToNot(HaveOccurred())
			Expect(calls.calls()).To(HaveLen(1))
			Expect(calls.calls()[0].Documents).To(HaveLen(80))
		})

		It("does not call the reranker when no collection found a passage", func() {
			calls := &modelCalls{}
			s, cfg := newModelService(calls)
			cfg.Collections.RerankerModel = "ranker"
			got, err := s.Merge(ctx, "q", [][]Passage{nil, nil}, 5)
			Expect(err).ToNot(HaveOccurred())
			Expect(got).To(BeEmpty())
			Expect(calls.calls()).To(BeEmpty())
		})

		It("leaves the candidates of one collection to the merged rerank", func() {
			calls := &modelCalls{}
			s, cfg := newModelService(calls)
			cfg.Collections.RerankerModel = "ranker"
			addText(s, userA, "notes", "a.txt", "the plan is blue")
			res, err := s.CandidatesForUser(ctx, userA, "notes", "plan", 1)
			Expect(err).ToNot(HaveOccurred())
			Expect(res).To(HaveLen(1))
			Expect(calls.calls()).To(BeEmpty(), "the candidates of one collection must not be reranked on their own")
		})
	})
})
