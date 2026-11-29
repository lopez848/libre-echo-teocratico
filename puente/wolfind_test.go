package main

import (
	"os"
	"strings"
	"testing"
)

func searchFixture(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("testdata/wol-search-domingos.html")
	if err != nil {
		t.Fatalf("fixture: %v", err)
	}
	return string(b)
}

// The search page carries its results in the HTML: a caption with the
// document link and title, and a ref line naming the publication.
func TestParseWOLSearchFindsTheDocuments(t *testing.T) {
	hits := ParseWOLSearch(searchFixture(t))
	if len(hits) < 3 {
		t.Fatalf("found %d results, want at least 3: %+v", len(hits), hits)
	}
	var article *wolHit
	for i := range hits {
		if hits[i].Doc == 202011166 {
			article = &hits[i]
		}
	}
	if article == nil {
		t.Fatalf("the article's own document is missing: %+v", hits)
	}
	if !strings.Contains(article.Title, "predicar los domingos") {
		t.Errorf("title %q", article.Title)
	}
	if !strings.Contains(article.Ref, "Ministerio del Reino 2011") {
		t.Errorf("ref %q, want the publication and year wol itself reports", article.Ref)
	}
}

// Two of the three results only mention the article inside a meeting
// programme. Reading those instead would read the wrong thing out loud.
func TestPickWOLHitPrefersTheArticleItself(t *testing.T) {
	hits := ParseWOLSearch(searchFixture(t))
	got, ok := pickWOLHit(hits, "¿Qué tal si sale a predicar los domingos?", "Ministerio del Reino", "2011")
	if !ok {
		t.Fatal("picked nothing from a search that clearly found the article")
	}
	if got.Doc != 202011166 {
		t.Fatalf("picked %d (%q), want 202011166, the article itself", got.Doc, got.Title)
	}
}

// The owner said the publication and the year; they decide when the titles
// are no help.
func TestPickWOLHitUsesThePublicationAndYear(t *testing.T) {
	hits := []wolHit{
		{Doc: 1, Title: "Sé feliz", Ref: "w 3/15 pág. 4 - La Atalaya 2015"},
		{Doc: 2, Title: "Sé feliz", Ref: "km 5/11 pág. 2 - Ministerio del Reino 2011"},
	}
	got, ok := pickWOLHit(hits, "Sé feliz", "Ministerio del Reino", "2011")
	if !ok || got.Doc != 2 {
		t.Fatalf("picked %+v, want the one from Ministerio del Reino 2011", got)
	}
	got, ok = pickWOLHit(hits, "Sé feliz", "La Atalaya", "")
	if !ok || got.Doc != 1 {
		t.Fatalf("picked %+v, want the Watchtower one", got)
	}
}

// Reading something nobody asked for is worse than saying it was not found.
func TestPickWOLHitRefusesWhenNothingMatches(t *testing.T) {
	hits := ParseWOLSearch(searchFixture(t))
	if got, ok := pickWOLHit(hits, "cómo criar gallinas ponedoras", "", ""); ok {
		t.Fatalf("picked %+v for a title that is not there", got)
	}
}

func TestParseWOLSearchWithNoResults(t *testing.T) {
	if hits := ParseWOLSearch("<html><body><p>nada</p></body></html>"); len(hits) != 0 {
		t.Fatalf("invented %d results: %+v", len(hits), hits)
	}
}

func TestParseWOLDocumentReadsArticleParagraphsInOrder(t *testing.T) {
	b, err := os.ReadFile("testdata/wol-km-201105-article.html")
	if err != nil {
		t.Fatalf("fixture: %v", err)
	}
	reading, err := ParseWOLDocument(string(b))
	if err != nil {
		t.Fatalf("parse document: %v", err)
	}
	if !strings.Contains(reading.Title, "predicar los domingos") {
		t.Errorf("title %q", reading.Title)
	}
	want := []string{"Era un sábado", "Durante el año 1927", "La mayoría de las personas", "Si usamos parte del domingo"}
	if len(reading.Pieces) != len(want) {
		t.Fatalf("got %d pieces, want %d: %+v", len(reading.Pieces), len(want), reading.Pieces)
	}
	for i, phrase := range want {
		if !strings.Contains(reading.Pieces[i].Text, phrase) {
			t.Errorf("piece %d is %q, want it to contain %q", i, reading.Pieces[i].Text, phrase)
		}
	}
	for i, piece := range reading.Pieces {
		if strings.TrimSpace(piece.Text) == "" {
			t.Errorf("piece %d is empty", i)
		}
		if strings.Contains(piece.Text, "No hay ningún video disponible") || strings.Contains(piece.Text, "hubo un error al cargar el video") {
			t.Errorf("piece %d includes player chrome: %q", i, piece.Text)
		}
	}
}

// The article is questions and answers: its four printed questions are half of
// it. The Watchtower parser has always read the question before its
// paragraph, and a generic reader that drops them reads a mutilated article.
func TestParseWOLDocumentReadsThePrintedQuestions(t *testing.T) {
	b, err := os.ReadFile("testdata/wol-km-201105-article.html")
	if err != nil {
		t.Fatalf("fixture: %v", err)
	}
	r, err := ParseWOLDocument(string(b))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	all := ""
	for _, p := range r.Pieces {
		all += p.Text + "\n"
	}
	for _, q := range []string{
		"nos enseña lo que hicieron Pablo",
		"dificultades ha vencido el pueblo de Jehová",
		"hace que el domingo sea un buen día",
		"alegría podemos obtener",
	} {
		if !strings.Contains(all, q) {
			t.Errorf("the printed question %q is never read", q)
		}
	}
	// And it is read before the paragraph that answers it, in the same piece,
	// the way the Watchtower reading already sounds.
	first := r.Pieces[0].Text
	iq := strings.Index(first, "nos enseña lo que hicieron Pablo")
	ia := strings.Index(first, "Era un sábado")
	if iq < 0 || ia < 0 || iq > ia {
		t.Errorf("the question must come before its paragraph, got %q", first)
	}
	if !strings.Contains(first, "Párrafo 1. Pregunta:") {
		t.Errorf("piece 0 should announce the paragraph like the Watchtower one: %q", first)
	}
}
