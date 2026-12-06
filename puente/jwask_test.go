package main

import "testing"

// The sentence that started this feature, as the owner wrote it (S1), and the
// one the recognizer produced for the publication (device log, 2026-11-29).
const (
	saidKingdomMinistry = "quiero que me lea un articulo del misterio del reino del 2011 llamado, " +
		"Que tal si sale a predicar los domingos? y no sabe q hacer quiero q puede " +
		"prepruducir o leer cualquier cosa de las web jw.org o wol.jw.org"
)

func TestAskedForUsesTheTitleHeSaid(t *testing.T) {
	cases := []struct {
		name                  string
		said, query           string
		pub, year             string
		wantQuery, wantPub    string
	}{
		{
			name:      "his own title beats the model's paraphrase",
			said:      saidKingdomMinistry,
			query:     "predicar los domingos",
			pub:       "Misterio del Reino",
			year:      "2011",
			wantQuery: "Que tal si sale a predicar los domingos?",
			wantPub:   "ministerio del reino", // case is irrelevant: everything downstream folds
		},
		{
			name:      "que se llama",
			said:      "lee el articulo que se llama la violencia pronto terminara",
			query:     "la violencia",
			wantQuery: "la violencia pronto terminara",
		},
		{
			name:      "titulado",
			said:      "quiero el articulo titulado Hacer buenos amigos",
			query:     "amigos",
			wantQuery: "Hacer buenos amigos",
		},
		{
			name:      "no marker leaves the model's query alone",
			said:      "lee algo sobre la violencia",
			query:     "la violencia",
			wantQuery: "la violencia",
		},
		{
			name:      "a one-word title is a coincidence, not a title",
			said:      "lee el articulo llamado vida",
			query:     "disfruta de la vida para siempre",
			wantQuery: "disfruta de la vida para siempre",
		},
		{
			name:      "the misheard publication is corrected inside the query too",
			said:      "lee algo del misterio del reino",
			query:     "misterio del reino",
			wantQuery: "ministerio del reino",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			q, pub, year := askedFor(c.said, c.query, c.pub, c.year)
			if q != c.wantQuery {
				t.Errorf("query = %q, want %q", q, c.wantQuery)
			}
			if c.wantPub != "" && pub != c.wantPub {
				t.Errorf("publication = %q, want %q", pub, c.wantPub)
			}
			if year != c.year {
				t.Errorf("year = %q, want it untouched (%q)", year, c.year)
			}
		})
	}
}

// A title that really is about a mystery must survive: the correction is for
// the publication's name, not for any word that sounds like it.
func TestAskedForKeepsARealMystery(t *testing.T) {
	q, _, _ := askedFor("lee el articulo que se llama el misterio sagrado", "el misterio sagrado", "", "")
	if q != "el misterio sagrado" {
		t.Errorf("query = %q, want %q", q, "el misterio sagrado")
	}
}
