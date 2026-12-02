package embed

//go:generate nu gen_bert_unicode.nu

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const maxTokens = 512

type tokenizer struct {
	vocab        map[string]int
	specials     map[string]int
	unknown      int
	prefix       string
	maxWordRunes int
}

type wordPieceConfig struct {
	Type    string         `json:"type"`
	Unknown string         `json:"unk_token"`
	Prefix  string         `json:"continuing_subword_prefix"`
	Limit   int            `json:"max_input_chars_per_word"`
	Vocab   map[string]int `json:"vocab"`
}

func parseTokenizer(data []byte) (tokenizer, error) {
	var config struct {
		Normalizer struct {
			Type         string `json:"type"`
			CleanText    bool   `json:"clean_text"`
			HandleCJK    bool   `json:"handle_chinese_chars"`
			Lowercase    bool   `json:"lowercase"`
			StripAccents *bool  `json:"strip_accents"`
		} `json:"normalizer"`
		PreTokenizer struct {
			Type string `json:"type"`
		} `json:"pre_tokenizer"`
		Model wordPieceConfig `json:"model"`
		Added []struct {
			ID         int    `json:"id"`
			Content    string `json:"content"`
			Special    bool   `json:"special"`
			Normalized bool   `json:"normalized"`
			SingleWord bool   `json:"single_word"`
			LStrip     bool   `json:"lstrip"`
			RStrip     bool   `json:"rstrip"`
		} `json:"added_tokens"`
	}
	if err := json.Unmarshal(data, &config); err != nil {
		return tokenizer{}, err
	}
	n := config.Normalizer
	if n.Type != "BertNormalizer" || !n.CleanText || !n.HandleCJK || !n.Lowercase ||
		(n.StripAccents != nil && !*n.StripAccents) || config.PreTokenizer.Type != "BertPreTokenizer" {
		return tokenizer{}, fmt.Errorf("unsupported BERT normalization or pre-tokenization")
	}
	model := config.Model
	unknown, ok := model.Vocab[model.Unknown]
	if model.Type != "WordPiece" || !ok || model.Prefix == "" || model.Limit <= 0 {
		return tokenizer{}, fmt.Errorf("invalid WordPiece configuration")
	}
	seen := make([]bool, len(model.Vocab))
	for token, id := range model.Vocab {
		if token == "" || id < 0 || id >= len(seen) || seen[id] {
			return tokenizer{}, fmt.Errorf("invalid WordPiece vocabulary ID %d for %q", id, token)
		}
		seen[id] = true
	}
	specials := make(map[string]int, len(config.Added))
	for _, added := range config.Added {
		id, ok := model.Vocab[added.Content]
		label, bracketed := strings.CutSuffix(strings.TrimPrefix(added.Content, "["), "]")
		if !ok || id != added.ID || !added.Special || added.Normalized || added.SingleWord || added.LStrip || added.RStrip ||
			!strings.HasPrefix(added.Content, "[") || !bracketed || label == "" || strings.ContainsAny(label, "[]") {
			return tokenizer{}, fmt.Errorf("unsupported added token %q", added.Content)
		}
		specials[added.Content] = id
	}
	return tokenizer{model.Vocab, specials, unknown, model.Prefix, model.Limit}, nil
}

func (t tokenizer) encode(text string) []int {
	var ids []int
	start := 0
	for i := 0; i < len(text) && len(ids) < maxTokens; i++ {
		if text[i] != '[' {
			continue
		}
		end := strings.IndexAny(text[i+1:], "[]")
		if end < 0 || text[i+1+end] != ']' {
			continue
		}
		end += i + 2
		if id, ok := t.specials[text[i:end]]; ok {
			ids = t.words(ids, text[start:i])
			ids = append(ids, id)
			start = end
			i = end - 1
		}
	}
	ids = t.words(ids, text[start:])
	// Model2Vec tokenizes without inserting [CLS] or [SEP] and drops [UNK].
	return slices.DeleteFunc(ids, func(id int) bool { return id == t.unknown })
}

func (t tokenizer) words(ids []int, text string) []int {
	if len(ids) >= maxTokens {
		return ids[:maxTokens]
	}
	normalized := normalizeBERT(text)
	start := 0
	for i, r := range normalized {
		if !unicode.IsSpace(r) && !bertPunctuation(r) {
			continue
		}
		ids = t.wordPiece(ids, normalized[start:i])
		start = i + utf8.RuneLen(r)
		if !unicode.IsSpace(r) {
			ids = t.wordPiece(ids, normalized[i:start])
		}
		if len(ids) >= maxTokens {
			return ids[:maxTokens]
		}
	}
	ids = t.wordPiece(ids, normalized[start:])
	return ids[:min(len(ids), maxTokens)]
}

func (t tokenizer) wordPiece(ids []int, word string) []int {
	if word == "" {
		return ids
	}
	if utf8.RuneCountInString(word) > t.maxWordRunes {
		return append(ids, t.unknown)
	}
	if id, ok := t.vocab[word]; ok {
		return append(ids, id)
	}
	base := len(ids)
	for start := 0; start < len(word); {
		prefix := ""
		if start > 0 {
			prefix = t.prefix
		}
		end := len(word)
		for end > start {
			if id, ok := t.vocab[prefix+word[start:end]]; ok {
				ids = append(ids, id)
				break
			}
			_, width := utf8.DecodeLastRuneInString(word[:end])
			end -= width
		}
		if end == start {
			return append(ids[:base], t.unknown)
		}
		start = end
	}
	return ids
}

func normalizeBERT(text string) string {
	var normalized []rune
	for _, r := range text {
		switch {
		case r == '\t' || r == '\n' || r == '\r':
			normalized = append(normalized, ' ')
		case r == utf8.RuneError || unicode.In(r, unicode.Cc, unicode.Cf, unicode.Co):
		case bertCJK(r):
			normalized = append(normalized, ' ')
			normalized = appendUnaccented(normalized, r)
			normalized = append(normalized, ' ')
		default:
			normalized = appendUnaccented(normalized, r)
		}
	}
	return string(normalized)
}

func appendUnaccented(out []rune, r rune) []rune {
	if r < utf8.RuneSelf {
		return append(out, unicode.ToLower(r))
	}
	if replacement, ok := bertDecomposition[r]; ok {
		for _, part := range replacement {
			out = appendBERTPart(out, part)
		}
		return out
	}
	if r >= 0xac00 && r <= 0xd7a3 {
		// Hangul syllable decomposition is algorithmic in Unicode NFD.
		offset := r - 0xac00
		out = append(out, 0x1100+offset/588, 0x1161+offset%588/28)
		if tail := offset % 28; tail != 0 {
			out = append(out, 0x11a7+tail)
		}
		return out
	}
	if unicode.Is(unicode.Mn, r) {
		return out
	}
	return appendBERTPart(out, r)
}

func appendBERTPart(out []rune, r rune) []rune {
	class := bertCombiningClass[r]
	r = unicode.ToLower(r)
	out = append(out, r)
	if class > 0 {
		i := len(out) - 1
		for i > 0 && bertCombiningClass[out[i-1]] > class {
			out[i] = out[i-1]
			i--
		}
		out[i] = r
	}
	return out
}

func bertPunctuation(r rune) bool {
	if r < utf8.RuneSelf {
		return r >= '!' && r <= '/' || r >= ':' && r <= '@' ||
			r >= '[' && r <= '`' || r >= '{' && r <= '~'
	}
	return unicode.IsPunct(r)
}

func bertCJK(r rune) bool {
	return r >= 0x4e00 && r <= 0x9fff || r >= 0x3400 && r <= 0x4dbf ||
		r >= 0x20000 && r <= 0x2a6df || r >= 0x2a700 && r <= 0x2b73f ||
		r >= 0x2b740 && r <= 0x2b81f || r >= 0x2b920 && r <= 0x2ceaf ||
		r >= 0xf900 && r <= 0xfaff || r >= 0x2f800 && r <= 0x2fa1f
}
