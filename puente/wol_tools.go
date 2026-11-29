package main

import (
	"context"
	"fmt"
	"math/rand"
	"strings"
	"sync"
	"time"
)

// wolWeek returns a time inside this week or the next one.
func wolWeek(week string) (time.Time, string) {
	t := svc.today()
	switch fold(strings.TrimSpace(week)) {
	case "siguiente", "proxima", "la proxima", "la siguiente", "next":
		return t.AddDate(0, 0, 7), "de la próxima semana"
	}
	return t, "de esta semana"
}

func wolCtx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 20*time.Second)
}

// startReading hands a reading to the resumable reader after a short
// intro. With direct, a reading short enough for agentd is answered whole.
func startReading(r Reading, intro string, direct bool) string {
	full := ""
	for _, p := range r.Pieces {
		full = strings.TrimSpace(full + " " + p.Text)
	}
	svc.Audio = nil
	if svc.Reader == nil || (direct && len(Speakable(full)) <= agentdReplyMax) {
		return full
	}
	svc.Reader.Start(r, 0)
	return intro
}

// playOfficial plays official recordings once agentd has said the intro.
func playOfficial(name string, tracks []Track) {
	if svc.Player == nil {
		return
	}
	if svc.Reader == nil {
		svc.Player.Start(name, tracks, false)
		return
	}
	svc.Reader.Forget()
	svc.Player.Stop() // the old music must not come back while the intro is spoken
	svc.Reader.AfterSilence(func() {
		if _, err := svc.Player.Start(name, tracks, false); err != nil {
			logf("official audio: %v", err)
		}
	})
}

// startMusic decides the order now (the reply names the first track) and
// starts playing once agentd has finished saying it.
func startMusic(name string, tracks []Track, shuffle bool) (Track, error) {
	if len(tracks) == 0 {
		return Track{}, errNoQueue
	}
	q := append([]Track(nil), tracks...)
	if shuffle {
		rand.Shuffle(len(q), func(i, j int) { q[i], q[j] = q[j], q[i] })
	}
	playOfficial(name, q)
	return q[0], nil
}

// watchtowerAudio starts the study article recording of the week of t.
func watchtowerAudio(ctx context.Context, t time.Time, label string) (*audioState, bool) {
	docID, page, err := svc.JW.weekDocRef(ctx, t, "Estudio de La Atalaya")
	if err != nil {
		return nil, false
	}
	a, err := svc.JW.AudioByDoc(ctx, docID)
	if err != nil {
		logf("wol watchtower audio: %v (using the voice)", err)
		return nil, false
	}
	return studyAudioState("el estudio de La Atalaya "+label, page, a), true
}

func readWatchtower(week string) string {
	if svc.JW == nil {
		return "Todavía no puedo leer La Atalaya."
	}
	t, label := wolWeek(week)
	ctx, cancel := wolCtx()
	defer cancel()
	if st, ok := watchtowerAudio(ctx, t, label); ok && svc.Player != nil {
		svc.Audio = st
		playOfficial(st.Name, []Track{{Title: st.Title, URL: st.URL}})
		return fmt.Sprintf("Pongo el audio del estudio de La Atalaya %s: %s.", label, st.Title)
	}
	r, err := svc.JW.Watchtower(ctx, t)
	if err != nil {
		logf("wol watchtower: %v", err)
		return "No pude traer el estudio de La Atalaya " + label + "."
	}
	return startReading(r, fmt.Sprintf("Voy a leer el estudio de La Atalaya %s: %s.", label, r.Title), false)
}

func readWorkbook(week string) string {
	if svc.JW == nil {
		return "Todavía no puedo leer la guía de actividades."
	}
	t, label := wolWeek(week)
	ctx, cancel := wolCtx()
	defer cancel()
	if docID, _, err := svc.JW.weekDocRef(ctx, t, "Vida y Ministerio"); err == nil && svc.Player != nil {
		if a, err := svc.JW.AudioByDoc(ctx, docID); err == nil {
			svc.Audio = nil
			playOfficial("la guía de actividades "+label, []Track{{Title: a.Title, URL: a.URL}})
			return "Pongo el audio de la guía de actividades " + label + "."
		}
	}
	r, _, err := svc.JW.Workbook(ctx, t)
	if err != nil {
		logf("wol workbook: %v", err)
		return "No pude traer la guía de actividades " + label + "."
	}
	return startReading(r, "Voy a leer la guía de actividades "+label+".", false)
}

func readWeeklyBible(week string) string {
	if svc.JW == nil {
		return "Todavía no puedo leer la Biblia."
	}
	t, label := wolWeek(week)
	ctx, cancel := wolCtx()
	defer cancel()
	if page, err := svc.JW.weekDoc(ctx, t, "Vida y Ministerio"); err == nil && svc.Player != nil {
		if _, weekly, err := ParseWorkbook(page); err == nil {
			if book, from, to, ok := ParseWeeklyReading(weekly); ok {
				var tracks []Track
				for ch := from; ch <= to; ch++ {
					a, err := svc.JW.BibleAudio(ctx, book, ch)
					if err != nil {
						tracks = nil
						break
					}
					tracks = append(tracks, Track{Title: bibleTitle(book, ch, 0, 0), URL: a.URL})
				}
				if len(tracks) > 0 {
					svc.Audio = nil
					playOfficial("la lectura bíblica "+label, tracks)
					return fmt.Sprintf("Pongo el audio de la lectura bíblica %s: %s.", label, chapterRange(book, from, to))
				}
			}
		}
	}
	r, err := svc.JW.WeeklyBibleReading(ctx, t)
	if err != nil {
		logf("wol weekly reading: %v", err)
		return "No pude traer la lectura bíblica " + label + "."
	}
	return startReading(r, fmt.Sprintf("Voy a leer la lectura bíblica %s: %s.", label, r.Title), false)
}

func readBible(bookName string, chapter, from, to int) string {
	if svc.JW == nil {
		return "Todavía no puedo leer la Biblia."
	}
	book, _, ok := BibleBook(bookName)
	if !ok {
		return "No encontré ese libro de la Biblia."
	}
	if chapter <= 0 {
		return "¿Qué capítulo quieres?"
	}
	if from > 0 && to < from {
		to = from
	}
	ctx, cancel := wolCtx()
	defer cancel()
	if svc.Player != nil {
		if a, err := svc.JW.BibleAudio(ctx, book, chapter); err == nil {
			u, ok := a.URL, true
			if from > 0 {
				var s, e float64
				s, e, ok = verseSpan(a, from, to)
				u = withFragment(a.URL, s, e)
			}
			if ok {
				svc.Audio = nil
				title := bibleTitle(book, chapter, from, to)
				playOfficial(title, []Track{{Title: title, URL: u}})
				return title + "."
			}
		}
	}
	r, err := svc.JW.Bible(ctx, book, chapter, from, to)
	if err != nil {
		logf("wol bible: %v", err)
		return "No pude traer ese texto de la Biblia."
	}
	return startReading(r, "Voy a leer "+r.Title+".", true)
}

func resumeReading() string {
	if svc.Reader == nil {
		return "No hay ninguna lectura para continuar."
	}
	title, para, ok := svc.Reader.Resume()
	if !ok {
		return "No hay ninguna lectura para continuar."
	}
	if para == 0 {
		return "Sigo con " + title + "."
	}
	return fmt.Sprintf("Sigo con %s, desde el párrafo %d.", title, para)
}

func readParagraph(n int) string {
	if svc.Reader == nil || n <= 0 {
		return "¿Qué párrafo quieres?"
	}
	if svc.Audio == nil && !svc.Reader.Loaded() && svc.JW != nil && svc.Player != nil {
		// Nothing loaded yet: this week's study article recording, if any.
		ctx, cancel := wolCtx()
		st, ok := watchtowerAudio(ctx, svc.today(), "de esta semana")
		cancel()
		if ok {
			svc.Audio = st
		}
	}
	if svc.Audio != nil {
		u, ok := svc.Audio.jump(n)
		if !ok {
			return fmt.Sprintf("Ese artículo no tiene párrafo %d.", n)
		}
		playOfficial(svc.Audio.Name, []Track{{Title: svc.Audio.Title, URL: u}})
		return fmt.Sprintf("Leyendo el párrafo %d de %s.", n, svc.Audio.Title)
	}
	title, ok := svc.Reader.Jump(n)
	if !ok && !svc.Reader.Loaded() && svc.JW != nil {
		// Nothing loaded yet: open this week's study article.
		ctx, cancel := wolCtx()
		r, err := svc.JW.Watchtower(ctx, svc.today())
		cancel()
		if err != nil {
			logf("wol watchtower: %v", err)
			return "No pude traer el estudio de La Atalaya de esta semana."
		}
		svc.Reader.Start(r, len(r.Pieces))
		svc.Reader.Stop()
		title, ok = svc.Reader.Jump(n)
	}
	if !ok {
		return fmt.Sprintf("Ese artículo no tiene párrafo %d.", n)
	}
	return fmt.Sprintf("Leyendo el párrafo %d de %s.", n, title)
}

func readBookStudy(week string) string {
	if svc.JW == nil {
		return "Todavía no puedo leer el estudio de libro."
	}
	t, label := wolWeek(week)
	ctx, cancel := wolCtx()
	defer cancel()
	if docID, title, err := svc.JW.bookStudyRef(ctx, t); err == nil && svc.Player != nil {
		if a, err := svc.JW.AudioByDoc(ctx, docID); err == nil {
			svc.Audio = nil
			playOfficial("el estudio bíblico de la congregación "+label, []Track{{Title: title, URL: a.URL}})
			return fmt.Sprintf("Pongo el audio del estudio bíblico de la congregación %s: %s.", label, title)
		}
	}
	r, err := svc.JW.BookStudy(ctx, t)
	if err != nil {
		logf("wol book study: %v", err)
		return "No pude traer el estudio bíblico de la congregación " + label + "."
	}
	return startReading(r, fmt.Sprintf("Voy a leer el estudio bíblico de la congregación %s: %s.", label, r.Title), false)
}

// jwFeatures lists every jw.org voice feature and how to ask for it. The
// help answer is built from it, and a test fails when a new jw.org tool is
// added without an entry here.
var jwFeatures = []struct {
	Tools []string
	Say   string
}{
	{[]string{"daily_text"}, "Leer el texto diario de hoy, de mañana o de ayer: di «lee el texto diario»."},
	{[]string{"read_watchtower"}, "Leer el estudio de La Atalaya de esta semana o de la próxima semana: «lee el estudio de La Atalaya»."},
	{[]string{"read_workbook"}, "Leer la guía de actividades de la reunión: «lee la guía de actividades»."},
	{[]string{"read_book_study"}, "Leer el estudio de libro de la congregación: «lee el estudio de libro»."},
	{[]string{"read_weekly_bible_reading"}, "Leer la lectura bíblica de la semana: «lee la lectura bíblica de esta semana»."},
	{[]string{"read_bible"}, "Leer cualquier capítulo o versículo de la Biblia: «lee Juan 3, versículo 16» o «lee el Salmo 23»."},
	{[]string{"read_jw"}, "Leer cualquier otra cosa de jw.org: un artículo viejo, una revista de un año, un capítulo de un libro. Dime el nombre y, si lo sabes, la publicación y el año: «léeme el artículo del Ministerio del Reino del 2011 que se llama ¿Qué tal si sale a predicar los domingos?»."},
	{[]string{"play_jw_music"}, "Poner música de jw.org: «pon Música internacional» o «pon Canciones originales»."},
	{[]string{"play_morning_worship"}, "Poner la adoración matutina más reciente: «pon la adoración matutina más reciente», o varias en orden aleatorio: «pon adoraciones matutinas»."},
	{[]string{"play_jw_broadcasting"}, "Poner JW Broadcasting: «pon el programa mensual de JW Broadcasting» para el de este mes, o «pon discursos», «pon experiencias», «pon producciones», «pon videos para niños», «para jóvenes» o «para la familia», «pon la graduación de Galaad», «pon la reunión anual», «pon programas especiales» o «pon la asamblea regional». Las producciones van con audiodescripción, que cuenta lo que pasa en pantalla."},
	{[]string{"resume_reading", "read_paragraph"}, "Mientras leo o suena algo, di «pausa» y después «sigue», «continuar» o «reanudar» para seguir donde quedó; «para» lo detiene todo; y «lee el párrafo 5» salta a un párrafo."},
}

// jwHelp tells the owner everything Mia can do with jw.org and how to ask.
var jwHelp = func() string {
	parts := []string{"Con jw.org puedo hacer esto."}
	for _, f := range jwFeatures {
		parts = append(parts, f.Say)
	}
	return strings.Join(parts, " ")
}()

// isJWHelpQuestion recognizes "¿qué puedes hacer con jw.org?" however the
// speech recognizer spells jw.org, so the full list never depends on the
// model choosing the right tool.
func isJWHelpQuestion(text string) bool {
	f := fold(text)
	asks := false
	for _, a := range []string{"que puedes hacer", "que sabes hacer", "que mas puedes hacer", "que cosas puedes hacer", "que opciones"} {
		if strings.Contains(f, a) {
			asks = true
		}
	}
	if !asks {
		return false
	}
	for _, k := range []string{"jw", "jota", "doble uve", "punto org", "biblioteca en linea", "wol"} {
		if strings.Contains(f, k) {
			return true
		}
	}
	return false
}

func playMorningWorship(mode string) string {
	if svc.JW == nil || svc.Player == nil {
		return "Todavía no puedo poner la adoración matutina."
	}
	ctx, cancel := wolCtx()
	defer cancel()
	tracks, err := svc.JW.MorningWorship(ctx)
	if err != nil || len(tracks) == 0 {
		logf("jw morning worship: %v", err)
		return "No pude traer las adoraciones matutinas de jw.org."
	}
	if f := fold(mode); strings.Contains(f, "reciente") || strings.Contains(f, "ultima") || strings.Contains(f, "nueva") {
		first, err := startMusic("la adoración matutina más reciente", tracks[:1], false)
		if err != nil {
			return failed(err)
		}
		return "Poniendo la adoración matutina más reciente: " + spoken(first.Title) + "."
	}
	first, err := startMusic("adoraciones matutinas", tracks, true)
	if err != nil {
		return failed(err)
	}
	return "Poniendo adoraciones matutinas en orden aleatorio. Empieza " + spoken(first.Title) + "."
}

// jwOffer is the article the bridge last offered to read out loud.
//
// When it offers one ("¿Quieres Centrarse en los demás?"), a plain "sí" has
// to read THAT article. Leaving the yes to the model cost the owner two turns
// on the device: it asked what he wanted to do with the article, and then
// said the tool call out loud instead of making it.
var jwOffer = &offeredRead{Window: 90 * time.Second}

// offeredRead remembers one offer for as long as the answer to it can still
// arrive.
type offeredRead struct {
	mu  sync.Mutex
	hit wolHit
	at  time.Time

	Window time.Duration
	Now    func() time.Time // the tests move time
}

func (o *offeredRead) now() time.Time {
	if o.Now != nil {
		return o.Now()
	}
	return time.Now()
}

func (o *offeredRead) remember(hit wolHit) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.hit, o.at = hit, o.now()
}

func (o *offeredRead) clear() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.hit, o.at = wolHit{}, time.Time{}
}

// take hands the offer over once and forgets it, whatever the answer turns
// out to be: an offer is about the question just asked, not about the rest of
// the conversation.
func (o *offeredRead) take() (wolHit, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	hit, at := o.hit, o.at
	o.hit, o.at = wolHit{}, time.Time{}
	if hit.Doc == 0 || at.IsZero() || o.now().Sub(at) > o.Window {
		return wolHit{}, false
	}
	return hit, true
}

// offerYes is every way the owner says yes to a question with one article in
// it. Anything longer is a new request, not an answer.
var offerYes = map[string]bool{
	"si": true, "si por favor": true, "sip": true, "claro": true,
	"claro que si": true, "dale": true, "bueno": true, "ok": true,
	"okey": true, "esa": true, "ese": true, "ese mismo": true,
	"esa misma": true, "ese si": true, "esa si": true, "correcto": true,
	"exacto": true, "si quiero": true, "quiero ese": true, "quiero esa": true,
	"leelo": true, "lee ese": true, "lee esa": true, "si leelo": true,
	"afirmativo": true, "por favor": true, "aja": true, "eso": true,
	"eso mismo": true, "si ese": true, "si esa": true,
}

// takeOfferedRead reads the article the bridge just offered when the answer
// is a plain yes.
func takeOfferedRead(user string) (string, bool) {
	hit, ok := jwOffer.take()
	if !ok || !offerYes[fold(user)] {
		return "", false
	}
	if svc.JW == nil {
		return "", false
	}
	logf("wol offer accepted: %q (%d)", hit.Title, hit.Doc)
	return readWOLHit(hit), true
}

// plainTitle drops the marks a title carries of its own, so it can be said
// inside another sentence.
func plainTitle(title string) string {
	return strings.Trim(strings.TrimSpace(title), " \u00bf?\u00a1!\"\u201c\u201d\u00ab\u00bb\u2026.")
}

// offerSay builds the question that offers one article.
//
// The title goes in plain and the question goes at the end: putting a title
// that is itself a question inside another one made the speaker say
// "\u00bfQuieres \u00bfC\u00f3mo puedo superar la muerte de alguien?", and
// the cloud voice refused the piece that was left as pure punctuation.
func offerSay(lead string, hit wolHit) string {
	say := lead + " " + plainTitle(hit.Title)
	if src := wolSource(hit.Ref); src != "" {
		say += ", de " + src
	}
	return say + ". \u00bfQuieres que lo lea?"
}

// readWOLHit opens one document wol named and reads it.
func readWOLHit(hit wolHit) string {
	ctx, cancel := wolCtx()
	defer cancel()
	r, err := svc.JW.Document(ctx, hit)
	if err != nil {
		logf("wol document %d (%q): %v", hit.Doc, hit.Title, err)
		return "Encontré " + hit.Title + " pero no pude abrirlo."
	}
	say := "Voy a leer " + r.Title
	if src := wolSource(hit.Ref); src != "" {
		say += ", de " + src
	}
	return startReading(r, say+".", false)
}

// readFromJW searches wol for whatever the owner named and reads it.
//
// Unlike the other readings, nothing here is known in advance: the
// publication and the year said out loud come from what wol returned, so the
// answer can never claim to have opened something it did not.
func readFromJW(query, publication, year string) string {
	if svc.JW == nil {
		return "Todavía no puedo buscar en jw.org."
	}
	if strings.TrimSpace(query) == "" {
		return "Dime el nombre del artículo o del capítulo que quieres que lea."
	}
	ctx, cancel := wolCtx()
	defer cancel()
	found, err := svc.JW.FindCandidates(ctx, query, publication, year)
	if err != nil {
		logf("wol find %q (%s %s): %v", query, publication, year, err)
		// wol matches whole words, so one wrong ending ("la huella" for "las
		// huellas") empties the search. Offer what is actually there rather
		// than asking him to guess his own words again.
		if near, lerr := svc.JW.FindLoose(ctx, query, publication, year); lerr == nil && len(near) > 0 {
			jwOffer.remember(near[0])
			return offerSay("No encontré ese nombre exacto. Lo más parecido es", near[0])
		}
		jwOffer.clear()
		return "No encontré nada en jw.org con ese nombre. ¿De qué publicación y de qué año es?"
	}
	// Several could be it and nothing he said settles it: ask instead of
	// guessing. The question names the first candidate with its publication,
	// so a plain "sí" is enough: the follow-up hands this question back to
	// the model as history, and the full title travels with it.
	if wolAmbiguous(found, wolQuery(query), publication, year) {
		best := found[0]
		jwOffer.remember(best)
		return offerSay("Encontré varios con ese nombre. El primero es", best)
	}
	jwOffer.clear()
	return readWOLHit(found[0])
}

