package service

import (
	"context"
	"log/slog"
	"math"
	"strings"
	"unicode"

	"github.com/niuniu-dev/niuniu/internal/store"
)

// BotMemoryRelevanceProvider scores how relevant each candidate memory is to
// a query. Scores are returned per memory id and should be in [0, 1]. The
// default implementation is a lexical BM25 provider; callers can replace it
// with an FTS-backed, embedding-backed or hybrid implementation through
// BotMemoryService.SetRelevanceProvider.
type BotMemoryRelevanceProvider interface {
	ScoreBotMemories(ctx context.Context, query string, candidates []store.BotMemory) (map[int64]float64, error)
}

// BotMemoryEmbeddingProvider is an optional semantic-relevance hook. When set,
// its cosine similarity is fused with the lexical provider score. Implementations
// can call any embedding model/API; failures are logged and ignored so memory
// retrieval always degrades to the lexical ranking.
type BotMemoryEmbeddingProvider interface {
	EmbedBotMemoryTexts(ctx context.Context, texts []string) ([][]float32, error)
}

// lexicalBotMemoryRelevanceProvider implements BM25 over the candidate set.
// Chinese text is tokenized into bigrams (single-rune runs stay unigrams) and
// ASCII text into lower-cased words, which gives much better ranking than plain
// substring matching while staying dual-driver (no DB-specific FTS table).
type lexicalBotMemoryRelevanceProvider struct{}

func (lexicalBotMemoryRelevanceProvider) ScoreBotMemories(_ context.Context, query string, candidates []store.BotMemory) (map[int64]float64, error) {
	out := make(map[int64]float64, len(candidates))
	if len(candidates) == 0 || strings.TrimSpace(query) == "" {
		return out, nil
	}
	queryTokens := uniqueBotMemoryTokens(botMemoryTextTokens(query))
	if len(queryTokens) == 0 {
		return out, nil
	}

	type docStats struct {
		tf     map[string]int
		length int
	}
	docs := make([]docStats, len(candidates))
	df := make(map[string]int, len(queryTokens))
	totalLen := 0
	for i, c := range candidates {
		tokens := botMemoryTextTokens(c.Content + " " + c.Kind)
		tf := make(map[string]int, len(tokens))
		for _, tok := range tokens {
			tf[tok]++
		}
		docs[i] = docStats{tf: tf, length: len(tokens)}
		totalLen += len(tokens)
		for _, tok := range queryTokens {
			if tf[tok] > 0 {
				df[tok]++
			}
		}
	}
	avgdl := float64(totalLen) / float64(len(candidates))
	if avgdl < 1 {
		avgdl = 1
	}
	const (
		k1 = 1.2
		b  = 0.75
	)
	n := float64(len(candidates))
	raw := make([]float64, len(candidates))
	maxRaw := 0.0
	for i := range candidates {
		d := docs[i]
		dl := float64(d.length)
		if dl < 1 {
			dl = 1
		}
		sum := 0.0
		for _, tok := range queryTokens {
			tf := float64(d.tf[tok])
			if tf == 0 {
				continue
			}
			dfv := float64(df[tok])
			idf := math.Log(1 + (n-dfv+0.5)/(dfv+0.5))
			sum += idf * (tf * (k1 + 1)) / (tf + k1*(1-b+b*dl/avgdl))
		}
		raw[i] = sum
		if sum > maxRaw {
			maxRaw = sum
		}
	}

	lowerQuery := strings.ToLower(strings.TrimSpace(query))
	queryRunes := len([]rune(lowerQuery))
	for i, c := range candidates {
		rel := 0.0
		if maxRaw > 0 {
			rel = raw[i] / maxRaw
		}
		if rel > 0 && queryRunes >= 2 && strings.Contains(strings.ToLower(c.Content), lowerQuery) {
			rel = math.Min(1, rel*0.85+0.15)
		}
		out[c.ID] = rel
	}
	return out, nil
}

// botMemoryTextTokens tokenizes content/query into lower-cased ASCII words and
// CJK bigrams (unigrams for single-character runs).
func botMemoryTextTokens(text string) []string {
	text = strings.ToLower(text)
	var tokens []string
	var word strings.Builder
	var han []rune

	flushWord := func() {
		if word.Len() >= 2 {
			tokens = append(tokens, word.String())
		}
		word.Reset()
	}
	flushHan := func() {
		if len(han) == 0 {
			return
		}
		if len(han) == 1 {
			tokens = append(tokens, string(han))
		} else {
			for i := 0; i+1 < len(han); i++ {
				tokens = append(tokens, string(han[i:i+2]))
			}
		}
		han = han[:0]
	}
	for _, r := range text {
		switch {
		case r < 128 && (unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'):
			flushHan()
			word.WriteRune(r)
		case unicode.Is(unicode.Han, r):
			flushWord()
			han = append(han, r)
		default:
			flushWord()
			flushHan()
		}
	}
	flushWord()
	flushHan()
	return tokens
}

func uniqueBotMemoryTokens(tokens []string) []string {
	if len(tokens) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(tokens))
	out := make([]string, 0, len(tokens))
	for _, tok := range tokens {
		if seen[tok] {
			continue
		}
		seen[tok] = true
		out = append(out, tok)
	}
	return out
}

// fuseBotMemoryEmbeddingScores blends lexical relevance with embedding cosine
// similarity when an embedding provider is configured.
func fuseBotMemoryEmbeddingScores(ctx context.Context, provider BotMemoryEmbeddingProvider, query string, candidates []store.BotMemory, lexical map[int64]float64) map[int64]float64 {
	if provider == nil || len(candidates) == 0 || strings.TrimSpace(query) == "" {
		return lexical
	}
	texts := make([]string, 0, len(candidates)+1)
	texts = append(texts, query)
	for _, c := range candidates {
		texts = append(texts, c.Content)
	}
	vectors, err := provider.EmbedBotMemoryTexts(ctx, texts)
	if err != nil {
		slog.Warn("bot memory: embedding provider failed; using lexical relevance only", "error", err)
		return lexical
	}
	if len(vectors) != len(texts) {
		slog.Warn("bot memory: embedding provider returned unexpected vector count",
			"expected", len(texts), "got", len(vectors))
		return lexical
	}
	queryVec := vectors[0]
	if len(queryVec) == 0 {
		return lexical
	}
	out := make(map[int64]float64, len(candidates))
	for _, c := range candidates {
		out[c.ID] = lexical[c.ID]
	}
	for i, c := range candidates {
		cos := cosineSimilarity(queryVec, vectors[i+1])
		if math.IsNaN(cos) || math.IsInf(cos, 0) {
			cos = 0
		}
		semantic := (cos + 1) / 2
		if semantic < 0 {
			semantic = 0
		} else if semantic > 1 {
			semantic = 1
		}
		lex := lexical[c.ID]
		if lex < 0 {
			lex = 0
		} else if lex > 1 {
			lex = 1
		}
		out[c.ID] = lex*0.65 + semantic*0.35
	}
	return out
}

func cosineSimilarity(a, b []float32) float64 {
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	if n == 0 {
		return 0
	}
	var dot, na, nb float64
	for i := 0; i < n; i++ {
		x := float64(a[i])
		y := float64(b[i])
		dot += x * y
		na += x * x
		nb += y * y
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / (math.Sqrt(na) * math.Sqrt(nb))
}
