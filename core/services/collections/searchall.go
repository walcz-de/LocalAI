package collections

import (
	"context"

	"github.com/mudler/LocalAI/core/privacy"
	lagi "github.com/mudler/LocalAI/core/services/collections/backend"
)

// A search over several collections. The collections of one search can
// belong to several accounts (a shared collection is stored under its owner),
// so the caller runs the search of each collection, with the access check of
// each, and this file gives it the two ends: how many passages to ask each
// collection for, and how to make one answer of them.

// Passage is a passage of a search over several collections.
type Passage struct {
	Collection string
	lagi.SearchResult
}

// maxMergedCandidates bounds the passages one merged search hands the
// reranker, however many collections it covers. It is what the largest
// search of one collection sends: 20 results, widened four times.
const maxMergedCandidates = 80

// mergedCandidateFactor widens a merged search for the reranker, as the
// backend widens the search of one collection.
const mergedCandidateFactor = 4

// CandidatesPerCollection is how many passages to ask each of n collections
// for, to answer a merged search with limit passages. Without a reranker any
// collection may hold all of the best passages, so each gives limit. With
// one, each gives up to four times as many, as far as the bound on the
// rerank call allows, and at least one.
func (s *Service) CandidatesPerCollection(limit, n int) int {
	if s.RerankerModel() == "" || n <= 0 {
		return limit
	}
	return max(1, min(limit*mergedCandidateFactor, maxMergedCandidates/n))
}

// CandidatesForUser searches a collection as SearchForUser does, and leaves
// the passages in the order of the vector engine when a reranker is set: Merge
// reranks them with those of the other collections.
func (s *Service) CandidatesForUser(ctx context.Context, userID, collection, query string, maxResults int) ([]lagi.SearchResult, error) {
	return s.SearchForUser(lagi.WithoutRerank(ctx), userID, collection, query, maxResults)
}

// Merge makes the answer of a search over several collections from the
// candidates of each, which are in the order their collection ranked them.
//
// With a reranker, one rerank call orders all the candidates and its score
// becomes the similarity of each passage. Without one, the passages are taken
// in turn, the best of every collection first, then the second of each: the
// scores of two collections cannot be compared in general (the postgres
// engine returns a rank fusion score, which only says where a passage stands
// in its own collection, and a collection can have an embedding model of its
// own), so the rank inside the collection is the one order that holds.
func (s *Service) Merge(ctx context.Context, query string, candidates [][]Passage, limit int) ([]Passage, error) {
	var all []Passage
	for rank := 0; ; rank++ {
		more := false
		for _, list := range candidates {
			if rank < len(list) {
				all = append(all, list[rank])
				more = true
			}
		}
		if !more {
			break
		}
	}
	model := s.RerankerModel()
	if model == "" || len(all) == 0 {
		return all[:min(limit, len(all))], nil
	}
	all = all[:min(maxMergedCandidates, len(all))]
	release, err := s.privateSearch(ctx, query)
	if err != nil {
		return nil, err
	}
	defer release()
	defer s.searches.hold(query, privacy.Normal)()
	docs := make([]string, len(all))
	for i, p := range all {
		docs[i] = p.Content
	}
	scores, err := lagi.Rerank(ctx, s.config("", ""), model, query, docs, limit)
	if err != nil {
		return nil, err
	}
	out := make([]Passage, 0, len(scores))
	for _, sc := range scores {
		p := all[sc.Index]
		p.Similarity = sc.Score
		out = append(out, p)
	}
	return out, nil
}
