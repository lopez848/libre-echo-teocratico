package main

import (
	"strings"
	"sync"
)

// What the owner says about an article, used before the model's own reading of
// it. The model is asked for a `query` in the owner's words, and mostly gives
// one, but it is free to paraphrase and the recognizer is free to mishear; both
// are cheap to correct deterministically here, where his sentence is still
// available.

// said holds what the owner said in the turn being served, so a tool can read
// his own words instead of the model's reading of them. The device serves one
// turn at a time; the mutex is here so the reading goroutine can never race
// the chat handler, not to queue turns.
var said struct {
	mu   sync.Mutex
	text string
}

func setSaidThisTurn(text string) {
	said.mu.Lock()
	said.text = text
	said.mu.Unlock()
}

func saidThisTurn() string {
	said.mu.Lock()
	defer said.mu.Unlock()
	return said.text
}

// titleMarkers are the ways he names a title out loud, as word sequences so
// that punctuation stuck to a word ("llamado,") does not hide the marker.
// Longest first, so "que se llama" wins over "se llama".
var titleMarkers = [][]string{
	{"que", "se", "llama"},
	{"que", "se", "titula"},
	{"se", "llama"},
	{"se", "titula"},
	{"llamado"}, {"llamada"},
	{"titulado"}, {"titulada"},
}

// titleSaid returns the title the owner named in his own words, or "" when his
// sentence marks none.
//
// Why it exists: he says the title and the model passes on its own version of
// it. His words are the evidence; a paraphrase is a guess. The gate that
// decides whether a result counts (wolTitleScore) measures how many of the
// TITLE's words the query holds, so handing it more of his real words can only
// help: matched can grow and never shrink.
//
// A tail of one word is refused. One word that fills a whole title scored 100 %
// once and made the bridge read "VIDA" from Perspicacia when he had asked for
// "disfruta de la vida para siempre" (device log, 2026-11-29).
func titleSaid(said string) string {
	words := strings.Fields(said)
	folded := make([]string, len(words))
	for i, w := range words {
		folded[i] = fold(w)
	}
	for _, marker := range titleMarkers {
		for i := 0; i+len(marker) <= len(folded); i++ {
			if !matchWords(folded[i:], marker) {
				continue
			}
			tail := words[i+len(marker):]
			if title := titleTail(tail); title != "" {
				return title
			}
		}
	}
	return ""
}

func matchWords(have []string, want []string) bool {
	for i, w := range want {
		if have[i] != w {
			return false
		}
	}
	return true
}

// titleTail keeps the words of the title and drops what he said after it. A
// title ends where its own question or full stop ends: he asked for an article
// "llamado, Que tal si sale a predicar los domingos? y no sabe q hacer", and
// everything after the question mark is his, not the magazine's.
func titleTail(tail []string) string {
	for n, w := range tail {
		if strings.ContainsAny(w, "?!.") && fold(w) != "" {
			tail = tail[:n+1]
			break
		}
	}
	title := strings.Join(tail, " ")
	if len(strings.Fields(fold(title))) < 2 {
		return ""
	}
	return title
}

// misheardNames are publication names the recognizer writes as another word.
// Only phrases measured on the device belong here, and only phrases: the bare
// word would also rewrite a title that really is about a mystery.
var misheardNames = []struct{ heard, real string }{
	// "jw search: "misterio del reino", 18 results, 0 candidates" — he had
	// asked for Nuestro Ministerio del Reino (device log, 2026-11-29).
	{"misterio del reino", "ministerio del reino"},
}

// fixMisheard rewrites a misheard publication name wherever it appears, keeping
// every other word as he said it.
func fixMisheard(s string) string {
	words := strings.Fields(s)
	if len(words) == 0 {
		return s
	}
	folded := make([]string, len(words))
	for i, w := range words {
		folded[i] = fold(w)
	}
	for _, name := range misheardNames {
		heard := strings.Fields(name.heard)
		for i := 0; i+len(heard) <= len(folded); i++ {
			if !matchWords(folded[i:], heard) {
				continue
			}
			out := append([]string{}, words[:i]...)
			out = append(out, strings.Fields(name.real)...)
			out = append(out, words[i+len(heard):]...)
			return fixMisheard(strings.Join(out, " "))
		}
	}
	return strings.Join(words, " ")
}

// askedFor decides what to search with: what the owner said, corrected, beats
// the model's reading of it. It returns the query, publication and year that
// go to jw.org.
//
// The year is never touched here. It is already a soft filter (S5): the
// recognizer heard "dos mil once" as 2020 and a hard year turned an article
// that is there into "No encontré nada".
//
// Case is not preserved by the correction and does not need to be: every
// comparison downstream folds (fold, fuzzyEq, wolTitleWords), the search URL
// is case-insensitive, and the publication the speaker names out loud comes
// from what wol returned, never from this input.
func askedFor(said, query, publication, year string) (string, string, string) {
	if title := titleSaid(said); title != "" {
		query = title
	}
	return fixMisheard(query), fixMisheard(publication), year
}
