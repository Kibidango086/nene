package memory

import (
	"cmp"
	"math"
	"slices"
	"strings"
	"unicode"
)

// The word-based ranking is adapted from Alma's memories package
// (internal/memories/words.go): memories are stored as text and can be
// found by their words without any embedding model, including CJK text.

const (
	wordsThreshold = 0.05
	wordsEnough    = 4.0
	wordsShared    = 0.5
	cjkCharWeight  = 0.3
)

var stopWords = func() map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(`the a an and or but of to in on at by for from with without as is are was were be been being am do does did
		done have has had this that these those it its he she they them his her their we us our you your my me mine what which who whom how why
		when where there here can could will would should may might must shall not no yes if then than so too very just also about into over
		user users please ok okay
		用户 什么 怎么 这个 那个 一个 我们 你们 他们 可以 没有 不是 就是 还是 但是 因为 所以 如果 一下 知道 现在 时候
		ユーザー する です ます した して いる こと これ それ`) {
		m[w] = true
	}
	return m
}()

var stopChars = func() map[rune]bool {
	m := map[rune]bool{}
	for _, r := range "的了是在我你他她它们和与及或就都而也很不有这那个一上下来去到说要会着没好吗呢吧啊呀么什怎请把被让给对从为以用户のはがをにでとてもしたすいるんだなかられ" {
		m[r] = true
	}
	return m
}()

func isCJK(r rune) bool {
	return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul)
}

// textWords splits text into weighted terms: words of other scripts whole
// (with simple plural folding), CJK runs by character pair and character.
func textWords(text string) map[string]float64 {
	out := map[string]float64{}
	var run []rune
	cjk := false
	flush := func() {
		if len(run) == 0 {
			return
		}
		if !cjk {
			w := string(run)
			if !stopWords[w] && (len(run) > 1 || unicode.IsDigit(run[0])) {
				if n := len(w); n > 3 && w[n-1] == 's' && w[n-2] != 's' {
					w = w[:n-1]
				}
				out[w] = 1
			}
		} else if !stopWords[string(run)] {
			for i, r := range run {
				if !stopChars[r] {
					out[string(r)] = max(out[string(r)], cjkCharWeight)
				}
				if i == 0 {
					continue
				}
				pair := string(run[i-1 : i+1])
				switch a, b := stopChars[run[i-1]], stopChars[r]; {
				case stopWords[pair], a && b:
				case a, b:
					out[pair] = max(out[pair], 0.5)
				default:
					out[pair] = 1
				}
			}
		}
		run = run[:0]
	}
	for _, r := range strings.ToLower(text) {
		switch {
		case isCJK(r):
			if !cjk {
				flush()
			}
			cjk = true
			run = append(run, r)
		case unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r):
			if cjk {
				flush()
			}
			cjk = false
			run = append(run, r)
		default:
			flush()
		}
	}
	flush()
	return out
}

type wordRow struct {
	id   string
	text string
}

type scored struct {
	id    string
	score float64
}

// rankByWords scores rows against query, best first. A word few memories
// hold counts for more.
func rankByWords(query string, rows []wordRow) []scored {
	q := textWords(query)
	if len(q) == 0 || len(rows) == 0 {
		return nil
	}
	held := make([]map[string]float64, len(rows))
	in := map[string]int{}
	for i, r := range rows {
		held[i] = textWords(r.text)
		for w := range held[i] {
			if _, ok := q[w]; ok {
				in[w]++
			}
		}
	}
	least := 0.0
	for _, base := range q {
		least += base
	}
	least = min(least, wordsShared)
	n := float64(len(rows))
	weight := make(map[string]float64, len(q))
	total := 0.0
	for w, base := range q {
		weight[w] = base
		if df := in[w]; df > 0 {
			weight[w] = base * math.Log(1+n/float64(df)) / math.Log(1+n)
		}
		total += weight[w]
	}
	total = min(total, wordsEnough)
	var hits []scored
	for i, r := range rows {
		sum, shared := 0.0, 0.0
		for w := range held[i] {
			sum += weight[w]
			shared += q[w]
		}
		if score := min(sum/total, 1); shared >= least && score >= wordsThreshold {
			hits = append(hits, scored{r.id, score})
		}
	}
	slices.SortStableFunc(hits, func(a, b scored) int { return cmp.Compare(b.score, a.score) })
	return hits
}

// wordSimilarity is the cosine similarity of two texts' weighted terms.
func wordSimilarity(a, b string) float64 {
	wa, wb := textWords(a), textWords(b)
	if len(wa) == 0 || len(wb) == 0 {
		return 0
	}
	dot, na, nb := 0.0, 0.0, 0.0
	for w, va := range wa {
		na += va * va
		if vb, ok := wb[w]; ok {
			dot += va * vb
		}
	}
	for _, vb := range wb {
		nb += vb * vb
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / (math.Sqrt(na) * math.Sqrt(nb))
}

// normalizeContent normalizes text for exact-duplicate detection.
func normalizeContent(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(strings.TrimSpace(s))), " ")
}

// TextDoc is a searchable document for RankText.
type TextDoc struct {
	ID   string
	Text string
}

// TextMatch is one ranked result of RankText.
type TextMatch struct {
	ID    string
	Score float64
}

// RankText ranks arbitrary documents by word overlap with query.
func RankText(query string, docs []TextDoc) []TextMatch {
	rows := make([]wordRow, len(docs))
	for i, d := range docs {
		rows[i] = wordRow{id: d.ID, text: d.Text}
	}
	hits := rankByWords(query, rows)
	out := make([]TextMatch, len(hits))
	for i, h := range hits {
		out[i] = TextMatch{ID: h.id, Score: h.score}
	}
	return out
}
