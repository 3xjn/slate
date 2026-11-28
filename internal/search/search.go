package search

import (
	"cmp"
	"math"
	"slices"
	"strings"
	"unicode"

	"github.com/asher/swatch/internal/registry"
)

type Result struct {
	registry.Item
	Score float64 `json:"score"`
}

type ranked struct {
	index int
	score float64
}

// Rank combines ordinal ranks so cosine similarity and BM25F need no shared scale.
func Rank(items []registry.Item, query string, queryVector []float32, vectors map[string][]float32, limit int) []Result {
	terms := tokenize(query)
	lexical := bm25f(items, terms)
	semantic := make([]ranked, 0, len(items))
	if len(queryVector) > 0 {
		for i, item := range items {
			vector := vectors[item.Hash()]
			if len(vector) == len(queryVector) {
				semantic = append(semantic, ranked{i, cosine(vector, queryVector)})
			}
		}
		sortRanks(items, semantic)
	}
	ranks := lexical
	if len(semantic) > 0 {
		ranks = fuse(items, lexical, semantic, limit)
	}
	results := make([]Result, 0, min(limit, len(ranks)))
	for _, r := range ranks[:min(limit, len(ranks))] {
		results = append(results, Result{items[r.index], r.score})
	}
	return results
}

func cosine(a, b []float32) float64 {
	var score float64
	for i := range a {
		score += float64(a[i]) * float64(b[i])
	}
	return score
}

func sortRanks(items []registry.Item, ranks []ranked) {
	slices.SortFunc(ranks, func(a, b ranked) int {
		if order := cmp.Compare(b.score, a.score); order != 0 {
			return order
		}
		return strings.Compare(items[a.index].ID, items[b.index].ID)
	})
}

func fuse(items []registry.Item, lexical, semantic []ranked, limit int) []ranked {
	const k = 60
	cutoff := max(40, limit)
	scores := make(map[int]float64)
	for _, ranks := range [][]ranked{lexical, semantic} {
		for i, r := range ranks[:min(cutoff, len(ranks))] {
			scores[r.index] += 1 / float64(k+i+1)
		}
	}
	result := make([]ranked, 0, len(scores))
	for i, score := range scores {
		result = append(result, ranked{i, score})
	}
	sortRanks(items, result)
	return result
}

const fieldCount = 4

var weights = [fieldCount]float64{3.5, 2.4, 1.9, 0.6}
var lengthPenalty = [fieldCount]float64{0.35, 0.55, 0.65, 0.65}

type field struct {
	length int
	counts map[string]int
}

func bm25f(items []registry.Item, terms []string) []ranked {
	query := expand(terms)
	if len(query) == 0 || len(items) == 0 {
		return nil
	}
	docs := make([][fieldCount]field, len(items))
	var avg [fieldCount]float64
	frequency := make(map[string]int)
	exactNames := make([]bool, len(items))
	for i, item := range items {
		name := tokenize(item.Name)
		exactNames[i] = slices.Equal(name, terms)
		title := tokenize(item.Title)
		if !slices.Equal(name, title) {
			name = append(name, title...)
		}
		fields := [fieldCount][]string{
			name, tokenize(strings.Join(item.Categories, " ")), tokenize(item.Description),
			append(dependencyTerms(item.RegistryDependencies), dependencyTerms(item.Dependencies)...),
		}
		seen := make(map[string]bool)
		for j, tokens := range fields {
			avg[j] += float64(len(tokens))
			f := field{len(tokens), make(map[string]int)}
			for _, token := range tokens {
				if query[token] > 0 {
					f.counts[token]++
					seen[token] = true
				}
			}
			docs[i][j] = f
		}
		for token := range seen {
			frequency[token]++
		}
	}
	for i, sum := range avg {
		avg[i] = max(1, sum/float64(len(items)))
	}
	boostUnmatchedConcepts(query, frequency)
	keys := make([]string, 0, len(query))
	for token := range query {
		keys = append(keys, token)
	}
	slices.Sort(keys)
	results := make([]ranked, 0, len(items))
	for i, doc := range docs {
		var score float64
		for _, token := range keys {
			var tf float64
			for j, f := range doc {
				norm := 1 - lengthPenalty[j] + lengthPenalty[j]*float64(f.length)/avg[j]
				tf += weights[j] * float64(f.counts[token]) / norm
			}
			n := float64(frequency[token])
			idf := math.Log1p((float64(len(items)) - n + 0.5) / (n + 0.5))
			const saturation = 1.2
			score += query[token] * idf * (saturation + 1) * tf / (saturation + tf)
		}
		if score == 0 {
			continue
		}
		if exactNames[i] && items[i].Type == "registry:ui" {
			score *= 1.3
		} else if len(terms) <= 2 && items[i].Type == "registry:ui" {
			score *= 1.1
		}
		results = append(results, ranked{i, score})
	}
	sortRanks(items, results)
	return results
}

func dependencyTerms(deps []string) []string {
	var result []string
	for _, dep := range deps {
		dep, _, _ = strings.Cut(dep, "?")
		dep, _, _ = strings.Cut(dep, "#")
		if last := strings.LastIndexByte(dep, '/'); last >= 0 {
			dep = dep[last+1:]
		}
		if version := strings.LastIndexByte(dep, '@'); version > 0 {
			dep = dep[:version]
		}
		result = append(result, tokenize(strings.TrimSuffix(dep, ".json"))...)
	}
	return result
}

var synonymGroups = [][]string{
	{"timeline", "stepper", "progress", "stage", "milestone", "phase", "step"},
	{"search", "autocomplete", "combobox", "command", "palette", "suggestion", "typeahead"},
	{"toolbar", "toggle", "segmented", "bar"},
	{"chat", "thread", "message", "composer", "conversation"},
	{"modal", "dialog", "drawer", "sheet", "popover"},
	{"table", "grid", "list", "data"},
	{"chart", "graph", "sparkline", "plot"},
	{"alert", "toast", "banner", "notification"},
	{"group", "grouped", "grouping"},
}

func expand(terms []string) map[string]float64 {
	result := make(map[string]float64)
	for _, term := range terms {
		result[term] = 1
	}
	for _, group := range synonymGroups {
		matches := 0
		for _, term := range group {
			if slices.Contains(terms, term) {
				matches++
			}
		}
		if matches > 0 {
			weight := min(0.60, 0.28+0.16*float64(matches-1))
			for _, synonym := range group {
				result[synonym] = max(result[synonym], weight)
			}
		}
	}
	return result
}

// When multiple words name a concept but the catalog uses different terms,
// give the alternatives more weight than an isolated literal qualifier.
func boostUnmatchedConcepts(query map[string]float64, frequency map[string]int) {
	for _, group := range synonymGroups {
		var exact, covered int
		for _, term := range group {
			if query[term] == 1 {
				exact++
				covered += frequency[term]
			}
		}
		if exact > 1 && covered == 0 {
			for _, term := range group {
				query[term] = 1.2
			}
		}
	}
}

var stopWords = map[string]bool{
	"a": true, "an": true, "and": true, "as": true, "at": true, "by": true,
	"for": true, "from": true, "in": true, "of": true, "on": true, "or": true,
	"p": true, "the": true, "to": true, "with": true,
}

func tokenize(text string) []string {
	var lower strings.Builder
	runes := []rune(text)
	for i, r := range runes {
		if !unicode.IsLetter(r) {
			lower.WriteByte(' ')
			continue
		}
		if i > 0 && unicode.IsUpper(r) && (unicode.IsLower(runes[i-1]) ||
			i+1 < len(runes) && unicode.IsUpper(runes[i-1]) && unicode.IsLower(runes[i+1])) {
			lower.WriteByte(' ')
		}
		lower.WriteRune(unicode.ToLower(r))
	}
	var result []string
	for _, token := range strings.Fields(lower.String()) {
		switch token {
		case "suggested", "suggesting":
			token = "suggestion"
		case "statuses":
			token = "status"
		default:
			if len(token) > 3 && strings.HasSuffix(token, "s") &&
				!strings.HasSuffix(token, "ss") && !strings.HasSuffix(token, "us") && !strings.HasSuffix(token, "is") {
				token = strings.TrimSuffix(token, "s")
			}
		}
		if !stopWords[token] {
			result = append(result, token)
		}
	}
	return result
}
