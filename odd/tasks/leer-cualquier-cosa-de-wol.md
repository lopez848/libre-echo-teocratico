# Leer cualquier cosa de wol.jw.org

Objetivo: que el dueno pida por voz cualquier articulo o publicacion de
jw.org o wol.jw.org y el parlante lo encuentre y lo lea, sin que haya que
programar cada publicacion por separado.
Rama `feat/tv-control`. Entrega `ask-on-risk`. Pruebas: `GOTOOLCHAIN=local
~/.local/share/go-echo/go1.27.4/bin/go test ./...` dentro de `puente/`.

## Specs

S1 El pedido del dueno, verbatim (2026-11-28):
   "quiero que me lea un articulo del ministerio del reino del 2011 llamado,
   Que tal si sale a predicar los domingos? y no sabe q hacer quiero q puede
   prepruducir o leer cualquier cosa de las web jw.org o wol.jw.org"

S2 Buscar. El puente busca en wol con lo que el dueno diga, tal cual, y
   elige el documento. El buscador es
   `GET https://wol.jw.org/es/wol/s/r4/lp-s?q=<texto>` y sus resultados
   vienen en el HTML, cada uno con su enlace `/es/wol/d/r4/lp-s/<id>`
   (comprobado el 2026-11-28 con el articulo del pedido: la busqueda
   devolvio 202011161, 202011166 y 202011361).
   - El documento que se lee es el del articulo, no el que lo menciona: de
     esos tres, 202011166 es "¿Qué tal si sale a predicar los domingos?" y
     los otros dos son programas de semana que lo citan. El titulo del
     resultado tiene que parecerse a lo pedido.
   - Si el dueno nombra la publicacion o el año ("del ministerio del reino
     del 2011"), eso desempata.

S3 Leer. Un documento cualquiera de wol se lee por sus parrafos en orden,
   con su titulo primero. No hace falta la logica de preguntas del articulo
   de estudio: el articulo del pedido ya trae las preguntas dentro del
   texto ("1. ¿Qué nos enseña lo que hicieron Pablo y sus compañeros en
   Filipos?"). Se reusa el `Reader` que ya existe, con lo que siguen
   funcionando "sigue leyendo", "lee el párrafo N" y el corte por voz.

S5 La publicacion y el año orientan, no bloquean (del log del aparato,
   2026-11-28). El dueno dijo "dos mil once", el reconocedor escribio "dos
   milonce" y el modelo mando `year=2020`. Como el año era un filtro duro,
   el titulo correcto se descartaba y el dueno oia "No encontré nada" de un
   articulo que si esta. Ahora se busca con los dos datos, y si eso no da
   nada se reintenta sin el año y luego sin la publicacion. La respuesta
   hablada sigue diciendo la publicacion real que devolvio wol, asi que el
   dueno se entera de cual se abrio.

S6 Lo que el reconocedor rompe (del log del aparato, 2026-11-28). Mando
   "quetal si sale predicar los domingos": pego el arranque de la frase y
   wol no devuelve NADA con una palabra que no existe. Medido en vivo el
   mismo dia: esa frase da 0 resultados, "si sale predicar los domingos" da
   3 y el articulo esta. Si la busqueda vuelve vacia se quita la primera
   palabra y se pregunta otra vez, hasta dos veces y mientras queden mas de
   tres palabras. Solo se reintenta una busqueda VACIA: si hay resultados y
   ninguno encaja, el articulo no esta y reintentar seria arriesgarse a leer
   otra cosa.

S7 No abrir el microfono mientras el aparato lee (del log del aparato,
   2026-11-28). El anuncio de lectura trae el titulo del articulo, y un
   titulo puede ser una pregunta: "Voy a leer ¿Qué tal si sale a predicar
   los domingos?, de Ministerio del Reino 2011". El seguimiento se armo, el
   microfono se abrio, agentd empezo a escuchar y el puente corto su propia
   lectura (`listening: stopped the bridge's speech`). Lo que decide no es
   el texto sino el estado: si el puente ya esta leyendo o reproduciendo
   algo suyo, no se abre el microfono.

S8 Si hay varios candidatos, preguntar cual (decision del dueno el
   2026-11-28, eligio "Que pregunte cual" sobre leer el mas probable o
   dejarlo como estaba). Del log: pidio "la violencia" y no encontro nada
   aunque el articulo existe, porque el selector exigia dos palabras del
   titulo coincidentes y su frase traia una sola palabra util. Comprobado:
   `pickWOLHit("la violencia")` rechazaba "La violencia. Pronto terminará".
   - Un titulo corto produce candidatos.
   - Lo unico que decide cual se lee es lo que el dueno nombro (publicacion,
     año) o un titulo identico al que pidio. La semejanza del titulo NO
     decide: "La violencia en el mundo" no es mejor respuesta que "La
     violencia. Pronto terminará" por tener menos palabras.
   - Entre candidatos igual de buenos se respeta el orden de wol, que es su
     propia relevancia.
   - Si ninguno destaca, el parlante pregunta nombrando el primero con su
     publicacion ("Encontré varios con ese nombre. ¿Quieres X, de Y?"). Un
     "sí" basta, porque el seguimiento devuelve esa pregunta al modelo como
     historial y el titulo completo viaja con ella.

S9 Ofrecer lo que si existe cuando el nombre no calza (del log del aparato,
   2026-11-28). El dueno pidio "tras la huella de los incas" y no encontro
   nada tres veces. El articulo es real: "Tras las huellas de los incas",
   documento 101989085, g89 8/2 pags. 15-19, ¡Despertad! 1989. wol busca
   palabras completas, asi que "huella" no encuentra "huellas" y una sola
   palabra mal terminada deja la busqueda en cero. Comprobado el mismo dia:
   "huella de los incas" y "huella incas" dan 0 resultados, "los incas" da
   40 y entre ellos esta el articulo.
   - Cuando nada calza palabra por palabra, se busca la palabra mas
     distintiva sola (las mas largas primero, hasta dos intentos) y se
     conservan los resultados que comparten alguna palabra con lo pedido.
   - Lo que el dueno nombro ordena esos candidatos.
   - Eso NUNCA se lee solo: no es lo que pidio, asi que se ofrece como
     pregunta ("No encontré ese nombre exacto. ¿Quieres X, de Y?").

S10 El Indice no se lee (del log del aparato, 2026-11-29). El puente leyo
   "Voy a leer ASMA, de Índice 1986-2026": una entrada del Indice de las
   publicaciones, que es un catalogo de referencias a otras publicaciones y
   en voz alta no dice nada. En el intento siguiente leyo el articulo real,
   "Qué es el asma", de ¡Despertad! 1990. El Indice queda fuera de los
   candidatos, tanto en la busqueda normal como en la amplia.

S11 Un "si" lee lo que el puente acaba de ofrecer (del log del aparato,
   2026-11-29). Despues de "No encontre ese nombre exacto. ¿Quieres
   Centrarse en los demas?" el dueno contesto que si, y el modelo pregunto
   "¿Que quieres hacer con ese articulo?" en vez de leerlo. El puente
   recuerda el articulo que ofrecio y un "si" pelado lo abre sin volver a
   preguntarle al modelo. Cualquier otra respuesta olvida la oferta.

S12 Una llamada escrita en prosa se ejecuta, no se dice en voz alta (del log
   del aparato, 2026-11-29). El parlante dijo literalmente
   `read_jw con query="ideas para superar la soledad centrarse e...`, dos
   veces. Tambien dijo "¿Que quieres hacer con ese articulo ¿asi?",
   copiando el ejemplo "(¿asi?)" del prompt. Las dos frases que el modelo
   imito salen del prompt, y una llamada escrita asi se ejecuta.

S13 La oferta se dice como una sola frase (del log del aparato,
   2026-11-29). El parlante dijo "¿Quieres ¿Como puedo superar la
   muerte de alguien?": el titulo trae sus propios signos y quedo dentro de
   otra pregunta. La misma forma rompio la voz de la nube con
   "¡Paz y seguridad!": `riva ... Invalid text, only punctuation`. El
   titulo va sin sus signos y la pregunta va al final.

S14 Una frase larga no deja a wol sin resultados (del log del aparato y del
   sitio en vivo, 2026-11-29). El dueno leyo la revista en voz alta, "ideas
   para superar la soledad, hacer buenos amigos". wol exige que todas las
   palabras esten en el documento: esa frase devuelve 0 resultados y
   "hacer buenos amigos" devuelve 40, con el articulo entre ellos
   ("Hacer buenos amigos", ¡Despertad! 2026 num. 1, doc 102026006). La
   busqueda baja por escalones hasta las palabras del final, que son el
   titulo, y cada escalon se juzga contra todo lo que dijo.

S15 La pregunta nombra los dos y la respuesta elige (del sitio en vivo,
   2026-11-29). wol tiene de verdad dos articulos casi con el mismo nombre,
   "Como hacer buenos amigos" (¡Despertad! 2016) y "Hacer buenos amigos"
   (¡Despertad! 2026), y devuelve primero el que el dueno NO pidio. La
   pregunta nombra los dos con su publicacion y su ano, y la respuesta elige
   sin volver al modelo: por ano ("el de 2026", "el de dos mil veintiseis",
   "el del ochenta y nueve"), por publicacion ("el del Ministerio del
   Reino") o por orden ("el primero", "el segundo"). Una respuesta que calza
   con los dos, o con ninguno, pasa al modelo con la conversacion detras.

S16 Usar los operadores que wol documenta (investigacion en la red pedida por
   el dueno, 2026-11-29). El propio campo de busqueda de wol los lista:
   "* = uno o mas caracteres; ? = un caracter; \" \" = frase exacta;
   & = y; | = o; ! = no; () = agrupa combinaciones de palabras". Medido
   contra el sitio real:
     "tras la huella de los incas"  -> 0 resultados
     "huella* & incas*"             -> 2 resultados, uno es el articulo
     "predicar* & domingo*"         -> 40 resultados, el articulo primero
   El comodin resuelve el problema de la palabra entera dentro de la busqueda
   normal, asi que el articulo de los incas ya se LEE en vez de ofrecerse.
   Rechazado con medicion: el operador "|" trae el Anuario y Exodo (documentos
   largos que repiten una palabra) y no trae el articulo; y poner comodin a
   todas las palabras pierde el articulo
   ("que* & tal* & sale* & predicar* & domingo*", 3 resultados, ninguno es).

S17 Ejecutar tambien la llamada escrita como codigo (log del aparato,
   2026-11-29). El parlante leyo en voz alta:
     read_jw(query="Que hacer cuando la soledad duele", publicati...
   El modelo escribio la llamada con parentesis, forma que ni `textCall`
   (espera un objeto JSON) ni `proseCall` (espera pares sueltos) reconocia.
   Una llamada a una herramienta nunca es una respuesta hablada: los
   parentesis se quitan y los pares de dentro se leen igual.

S18 No leer un titulo que solo comparte UNA de sus palabras (log del aparato,
   2026-11-29). Pidio el libro "disfruta de la vida para siempre" y el
   parlante leyo "VIDA, de Perspicacia, volumen 2": esa palabra sola llenaba
   el titulo entero, asi que puntuaba 100 % y quedaba como unico candidato de
   40 resultados, es decir decisivo. Lo que decide es cuanto de lo que EL dijo
   sostiene el titulo, nunca el largo del titulo. Medido en vivo: wol no
   devuelve ese libro (19 resultados, todos documentos largos que contienen
   esas palabras: "Sirviendo con vida eterna en mira", el Anuario 1987, notas
   de Hebreos), asi que la unica respuesta honesta es decir que no lo
   encontro.

S19 Registrar lo que oyo y el primer escalon de la busqueda (log del aparato,
   2026-11-29). El log solo traia la respuesta: con la misma pregunta repetida
   tres veces ("¿que libro y año son esos") no habia forma de saber si lo
   habia oido mal o si habia ignorado su respuesta. Y el escalon 0 no se
   registraba, asi que cuando leyo el documento equivocado no se sabia con
   que palabras habia buscado.

S20 Nunca hablar una llamada que no se pudo leer (log del aparato, 2026-11-29;
   verificado en el codigo). Ampliar lo que se reconoce nunca impidio que una
   llamada NO reconocida llegue al parlante: cuando `textToolCall` falla, el
   contenido pasa directo a `cleanSpeech` y se habla. El dueño lo oyo dos
   veces. Una respuesta con la forma de una llamada no es una respuesta: el
   puente pregunta en vez de leerla.

S21 Usar la busqueda propia de jw.org antes que el HTML de wol ("implementemos
   el arreglo con go bien hecho", 2026-11-29; autorizado por el dueño tras
   medirla). wol exige TODAS las palabras y compara palabras enteras, asi que
   una palabra mal oida vacia la busqueda. Medido el mismo dia:
     wol  "maqueta el si sale a predicar los domingos" -> 0 resultados
     API  la misma frase -> "¿Que tal si sale a predicar los domingos?" #1
   El token es anonimo y publico (HTTP 200 sin credenciales, cache 1800 s) y
   vive 7 dias exactos (exp - iat = 604800). Por eso NO se escribe en el
   codigo: se pide en marcha, se guarda en memoria y se renueva ante un 401,
   una sola vez. wol queda detras como respaldo, con su escalera y su
   comodin. Los resultados de la API pasan por el MISMO filtro, para que una
   buena relevancia no pueda hacer que lea un documento que no sostiene nada
   de lo que dijo.

S22 Nunca mandar a la voz un trozo sin palabras (el dueño lo oyo como DOS
   VOCES, 2026-11-29). riva rechaza un trozo que es solo puntuacion
   ("Invalid text, only punctuation") y el respaldo entonces habla TODO el
   resto con la voz local (`wyoming.go`, `rest := strings.Join(parts[n:],
   " ")`), asi que un unico trozo malo cambia la voz hasta el final de la
   lectura. Los titulos son el origen: traen sus propios ¿? y ¡!, y un corte
   puede dejar un trozo con solo marcas.

S4 Decir lo que encontro. Antes de leer, el parlante dice en una frase que
   publicacion abrio. Si no encuentra nada, lo dice y no inventa. Las
   publicaciones y los años salen de lo que devuelve wol, nunca de la
   memoria del modelo.

S23 El titulo que el dueno dijo manda sobre la version del modelo (de las
   cinco investigaciones del 2026-11-29, el arreglo que todas pusieron
   primero). Cuando su frase marca un titulo ("llamado X", "que se llama X",
   "titulado X"), se busca con SUS palabras. El titulo acaba donde acaba su
   propia pregunta: pidio uno "llamado, Que tal si sale a predicar los
   domingos? y no sabe q hacer", y lo que sigue al signo de cierre es suyo,
   no de la revista. Un titulo de una sola palabra se rechaza, por lo mismo
   que S18: una palabra que llena un titulo entero es coincidencia.
   Comprobado antes de escribirlo: dar mas palabras suyas NO puede empeorar
   el filtro, porque `wolTitleScore` mide cuantas palabras DEL TITULO estan
   en la consulta, asi que `matched` solo puede crecer.

S24 El nombre de la publicacion mal oido se corrige (log del aparato,
   2026-11-29: `jw search: "misterio del reino", 18 results, 0 candidates`
   cuando habia pedido Nuestro Ministerio del Reino). Se corrigen FRASES
   medidas, nunca la palabra sola: "el misterio sagrado" tiene que seguir
   buscandose tal cual.

## Tasks

T1 [S2] buscar en wol y elegir el documento — ruta delegada (Codex,
    gpt-6-luna esfuerzo maximo; el dueno pidio usar Codex).
    [x] hecho. `puente/wolfind.go`: `wolHit`, `ParseWOLSearch`, `pickWOLHit`.
    RED: las pruebas no compilaban (`undefined: ParseWOLSearch`). GREEN: las
    5 pruebas que yo habia escrito pasan sin tocarlas, incluida la que exige
    elegir el articulo (202011166) y no los programas que lo citan.
T2 [S3] leer un documento cualquiera de wol — ruta delegada (Codex) mas una
    correccion mia.
    [x] hecho. `ParseWOLDocument` en el mismo archivo, reusando `reElem`,
    `articleBody`, `spoken` y `trimCitations` de `wol.go`.
    Defecto que encontre al verificar: descartaba los `<p class="qu">`, o
    sea las 4 preguntas impresas del articulo, que son la mitad de un
    articulo de preguntas y respuestas. El puente ya resolvia esto para La
    Atalaya (`ParseStudyArticle` lee la pregunta antes de su parrafo).
    Corregido con una prueba RED propia; ahora la pieza 1 empieza
    "Párrafo 1. Pregunta: ¿Qué nos enseña lo que hicieron Pablo…" y sigue con
    el parrafo.
T3 [S2 S4] la herramienta de voz y su cableado — ruta inline.
    [x] hecho. `FindReading` y `wolSource` en `wolfind.go`, `readFromJW` en
    `wol_tools.go`, la herramienta `read_jw` en `tools.go`, su entrada en
    `jwFeatures` (la ayuda) y una linea en el prompt del sistema.
    RED: `j.FindReading undefined`, `undefined: wolQuery`. GREEN: 9 pruebas
    nuevas, entre ellas que la respuesta hablada nombra la publicacion que
    devolvio wol y que si no encuentra nada no lee otra cosa.
T4 [S1] desplegar y leer el articulo del pedido — ruta inline.
    [x] hecho (2026-11-28). Al tercer intento el aparato leyo el articulo del
    dueno. Prueba objetiva, no su palabra ni la mia: el mezclador del aparato
    en ese momento, `{"state":"announcing","active":"announcement",
    "buses":{"announcement":true}}`, y en el log
    `follow-up: not armed, the bridge is reading or playing something`, que es
    el arreglo de S7 evitando el corte.
T16 [S16] ultimo escalon con el comodin de wol — ruta inline.
    [x] hecho (2026-11-29). `wolWildcardSearch` y `wolWildcardMinWord` en
    `wolfind.go`; el escalon de "soltar la primera palabra" bajo de dos veces
    a una, para que la escalera siga en 5 pasos como maximo. RED:
    `TestLadderEndsWithTheWildcardSearch`.
    GREEN en vivo: `wol search step 3: "huella* & incas*", 2 results,
    1 candidates` y el articulo 101989085 se lee con sus 32 parrafos, sin
    pregunta. La prueba en vivo de los incas paso de "lo ofrece" a "lo lee"
    (`TestWOLLiveReadsTheIncasArticle`).

T15 [S15] nombrar los dos y resolver la eleccion — ruta inline.
    [x] hecho (2026-11-29). `offeredRead` guarda hasta dos (`rememberMany`,
    `offerChoices`), mas `chooseSay`, `nameOf`, `offerWords`, `yearSaid` y
    `pickFromOffer` en `wol_tools.go`. RED:
    `TestTheQuestionNamesBothAndHisAnswerPicks` y
    `TestPickingOneOfTwoReadsItRightAway`.
    Comprobado en vivo con el pedido del dueno: la frase sale
    "Encontre varios; los dos mas parecidos son Como hacer buenos amigos, de
    ¡Despertad! 2016, y Hacer buenos amigos, de ¡Despertad! 2026.
    ¿Cual quieres?", y "el de 2026", "el de dos mil veintiseis" y "el
    segundo" eligen el de 2026; "el de ¡Despertad!" no elige ninguno,
    porque calza con los dos.

T14 [S14] bajar por escalones hasta las palabras del titulo — ruta inline.
    [x] hecho (2026-11-29). `wolSearchLadder`, `wolTailWords` y
    `narrowWOLHits` en `wolfind.go`; `rankWOLHits` ahora ordena por lo que el
    dueno nombro y despues por cuantas de sus palabras tiene el titulo. RED:
    `TestSearchLadderEndsWithTheWordsThatAreTheTitle` y
    `TestRankPrefersTheTitleThatHoldsMoreOfHisWords`.
    GREEN en vivo (`WOL_LIVE=1`): los pasos 1 y 2 devuelven 0 resultados y el
    paso 3, "hacer buenos amigos", devuelve 40 con 4 candidatos; con
    "¡Despertad! 2026" abre doc 102026006 "Hacer buenos amigos".
    Nota: sin el ano queda ambiguo de verdad, porque wol tiene
    "Como hacer buenos amigos" (¡Despertad! 2016) y "Hacer buenos
    amigos" (¡Despertad! 2026), asi que pregunta cual (S9).

T13 [S13] decir la oferta como una sola frase — ruta inline.
    [x] hecho (2026-11-29). `offerSay` y `plainTitle` en `wol_tools.go`, usados
    en las dos ramas que ofrecen. RED: `TestTheOfferReadsAsOneSentence`
    contaba dos signos de apertura.

T12 [S12] ejecutar la llamada escrita en prosa — ruta inline.
    [x] hecho (2026-11-29). `proseToolCall` en `main.go`, mas el prompt sin
    las dos frases que el modelo copiaba ("(¿asi?)" y "llama a read_jw
    con...") y con la orden de no escribir nunca el nombre de una herramienta.
    RED: `TestTextToolCallWrittenAsProse` con los cinco casos devolvia
    `"","",false`. GREEN: esa prueba mas las nueve formas que ya existian.

T11 [S11] leer lo ofrecido cuando dice que si — ruta inline.
    [x] hecho (2026-11-29). `offeredRead`/`jwOffer`/`takeOfferedRead` y
    `readWOLHit` en `wol_tools.go`, enganchado en `answer`. RED:
    `TestYesToAnOfferNeverReachesTheModel` devolvia la pregunta del modelo.
    GREEN: 4 pruebas (si lee, cualquier otra cosa olvida, una oferta vieja no
    se lee, y la pregunta recuerda lo que ofrecio).

T10 [S10] dejar el Indice fuera — ruta inline.
    [x] hecho (2026-11-29). `wolUnreadable` en `wolfind.go`, aplicado en
    `rankWOLHits` y en `FindLoose`. RED: las dos pruebas devolvian la entrada
    del Indice entre los candidatos.
T9 [S9] ofrecer el articulo que si existe — ruta inline.
    [x] hecho (2026-11-28). `FindLoose` en `wolfind.go` y su uso en
    `readFromJW`. RED: `j.FindLoose undefined`. GREEN: 2 pruebas con el caso
    del dueno mas la prueba en vivo `TestWOLLiveOffersTheIncasArticle`, que
    contra wol.jw.org registra `wol loose search: "incas", 40 results,
    offering "Tras las huellas de los incas"` y comprueba el documento
    101989085.
T8 [S8] preguntar cual cuando hay varios — ruta inline.
    [x] hecho (2026-11-28). `wolTitleScore`, `wolDecisive`, `rankWOLHits`,
    `wolAmbiguous`, `FindCandidates` y `Document`; `FindReading` queda como
    el camino de una sola respuesta clara. RED: `undefined: rankWOLHits`.
    Dos vueltas: la primera version ordenaba por semejanza de titulo y elegia
    "La violencia en el mundo" sin que nadie lo pidiera; mi propia prueba
    daba por bueno preferir un titulo, que tampoco tenia fundamento. Quedo
    que solo decide lo que el dueno nombra.
T6 [S7] no cortar la lectura con el microfono — ruta inline.
    [x] hecho (2026-11-28). `shouldFollowUp(reply, busy)` y `busySpeaking()`
    en `followup.go`, y el handler decide con ellas. RED:
    `undefined: shouldFollowUp`, con el anuncio real del log como caso.
T7 [S6] reintentar cuando el reconocedor pega palabras — ruta inline.
    [x] hecho (2026-11-28). RED: `nothing found for "quetal si sale predicar
    los domingos"`. GREEN: 2 pruebas, una de ellas prueba que una busqueda
    con resultados que no encajan NO se reintenta.
T5 [S5] un año o una publicacion mal oidos no pueden vaciar la busqueda —
    ruta inline.
    [x] hecho (2026-11-28). RED: `FindReading with a misheard year: wol:
    nothing found`. GREEN: 3 pruebas nuevas mas la prueba en vivo, que ahora
    busca tambien con el año 2020 que produjo el reconocedor esa noche.

T17 [S17] ejecutar la llamada escrita con parentesis — ruta inline.
    [x] hecho (2026-11-29). `parenCall` en `main.go`, aplicado al principio de
    `proseToolCall`. RED: `TestTextToolCallWrittenLikeCode` fallo con
    `textToolCall("read_jw(query=\"Que hacer cuando la soledad duele\", ...)")
    did not recognize a call`. GREEN: la prueba pasa, `go vet` limpio y
    `go test -race ./...` en verde (25.6 s).

T18 [S18] exigir dos de sus palabras antes de que un titulo sea candidato —
    ruta inline.
    [x] hecho (2026-11-29). En `wolTitleScore` la condicion
    `(len(titleWords) > 2 && matched < 2)` paso a `matched < 2`: el largo del
    titulo ya no excusa a un titulo de una palabra. RED:
    `TestAOneWordTitleIsNotTheAnswerToSeveralWords` fallo con
    `rankWOLHits kept 1 candidate(s), want none: "VIDA"`.
    GREEN: pasa, y la prueba en vivo
    `TestWOLLiveSaysNothingWhenTheBookIsNotThere` recorre la escalera entera
    (19, 40, 40, 40 resultados; 0 candidatos en los cuatro escalones) y
    termina en "nothing found". Las tres pruebas en vivo anteriores siguen en
    verde con el filtro mas estricto (WOL_LIVE=1).

T19 [S19] registrar lo que oyo y el escalon 0 — ruta inline.
    [x] hecho (2026-11-29). `FindCandidates` registra todos los escalones,
    incluido el 0; la linea normal del turno pasó a
    `turn %q done in %dms` con lo que oyo acortado a 60 caracteres (el modo
    `verbose` ya lo traia, pero esta apagado). Comprobacion estructural: el
    binario desplegado contiene `turn %q done in` y las pruebas en vivo
    muestran `wol search step 0: ...`. `go vet` limpio y
    `go test -race ./...` en verde (24.2 s).

T20 [S20] guardia que se niega a hablar una llamada no reconocida — ruta
    inline.
    [x] hecho (2026-11-29). `looksLikeToolCall`, `snakeWord` y `namedArg` en
    `main.go`; se aplica antes de `cleanSpeech` y responde
    "No te entendi bien. ¿Que quieres que haga?". RED:
    `TestAToolCallThatDoesNotParseIsNeverSpoken` fallo con
    `looksLikeToolCall("read_jw con query=") = false, want true: it would be
    spoken`. GREEN: pasa, con cuatro frases normales que siguen hablandose
    (incluida una con "="). `go vet` limpio, `go test -race ./...` en verde
    (24.1 s), desplegado y `running=installed`.

T21 [S21] busqueda de jw.org con token anonimo y respaldo en wol — ruta
    inline.
    [x] hecho (2026-11-29). `puente/jwsearch.go` nuevo: `jwAuth` (guarda el
    token entre busquedas, lo olvida ante un 401), `jwTokenExpiry` (lee exp
    sin verificar firma, porque el token es publico y no hay clave),
    `SearchJW`, `getBearer`, `jwDocOf`; campos `SearchAPI`, `TokenURL` y
    `auth` en `JW`; banderas `-jw-api` y `-jw-token` (vacia la primera y queda
    solo wol, sin recompilar); `FindCandidates` la intenta primero.
    RED: `jwsearch_test.go` no compilaba (SearchJW y los campos no existian).
    GREEN: 9 pruebas nuevas, entre ellas que el token se pide UNA vez y se
    guarda, que un 401 pide otro y reintenta una sola vez, que dos 401
    rinden, que un token vencido se reemplaza antes de usarlo, que lo que no
    tiene documento se descarta, que se respeta el orden de la API, que cae a
    wol cuando la API no trae nada (con la API pedida exactamente 1 vez) y
    que con `-jw-api=""` no se pide nada a jw.org.
    La prueba EN VIVO encontro un desajuste que el fixture escrito a mano no
    veia: en la respuesta real el `links` de un GRUPO es un arreglo vacio y el
    de un item es un objeto, asi que decodificarlos en un mismo tipo fallaba.
    Arreglado con `json.RawMessage` + `wolLink()`, y el fixture corregido para
    reflejar la respuesta real.
    GREEN en vivo (JW_API_LIVE=1): `jw search: "maqueta el si sale a predicar
    los domingos", 12 results, 1 candidates` -> doc 202011166; y
    `jw search: "misterio del reino", 18 results, 0 candidates`, es decir que
    una palabra mal oida sigue sin producir una lectura equivocada. Las tres
    pruebas en vivo de wol siguen en verde. `go vet` limpio,
    `go test -race ./...` en verde (24.2 s), desplegado y `running=installed`.

T22 [S22] ningun trozo sin palabras sale del divisor — ruta inline.
    [x] hecho (2026-11-29). `hasSpeech` en `wyoming.go`, aplicado en la
    recogida de frases y, sobre todo, como invariante en la UNICA salida de
    `SplitSentences`, que es por donde pasa todo lo que se sintetiza
    (`wyoming.go:154`, `longreply.go:21`, `reader.go:195`, `main.go:331`).
    RED: el caso "¿Asi? ¡! . ¿?" producia los trozos "¡!", "." y "¿?".
    GREEN: `TestNoPieceIsOnlyPunctuation`, con las frases reales del aparato
    y un parrafo largo que toma el segundo corte. `go vet` limpio,
    `go test -race ./...` en verde (24.7 s), desplegado y
    `running=installed`.
    Ademas la pregunta ofrecida se registra con 200 caracteres en vez de 60:
    a 60 se cortaba donde se nombra el articulo, y el dueño pregunto por una
    "Atalaya 2004" que no se podia rastrear en el log.

T23 [S23 S24] sus palabras antes que las del modelo — ruta inline.
    [x] hecho (2026-12-01). `puente/jwask.go`: `titleSaid` saca el titulo de
    su frase por marcadores ("llamado", "que se llama", "titulado"),
    cortandolo en su propio signo de cierre y rechazando un titulo de una
    palabra; `fixMisheard` corrige frases medidas de nombres de publicacion;
    `askedFor` las compone y es lo que `readFromJW` usa antes de buscar. La
    frase del turno viaja en `said`, puesta en `answer` con mutex, porque la
    lectura corre en otra goroutine.
    RED observado: `TestAskedForUsesTheTitleHeSaid` con `askedFor` como paso
    directo fallaba 4 de 6 casos (`query = "predicar los domingos", want
    "Que tal si sale a predicar los domingos?"`; `publication = "Misterio del
    Reino"` sin corregir), y los dos casos que NO deben cambiar nada ya
    pasaban.
    GREEN: los 6 mas `TestAskedForKeepsARealMystery`. `go vet` limpio,
    `go test ./...` en verde (34.4 s) y `go test -race ./...` en verde
    (60.2 s). SIN commit, SIN desplegar y SIN probar en vivo: el commit se
    denego y el aparato esta fuera de la red.
    Riesgo declarado, no cubierto por pruebas: si su frase pone la
    publicacion o el año DESPUES del titulo y sin signo de cierre ("llamado
    la violencia pronto terminara en la atalaya de 2016"), esas palabras
    entran en la consulta. Para la API de jw.org da igual o ayuda, pero la
    escalera de wol (el respaldo cuando la API no esta) exige todas las
    palabras y solo quita la primera en cada paso, asi que ahi puede quedarse
    sin resultados. Se decide con el log del proximo intento en vivo, no
    adivinando un recorte.

## Log

L1 2026-11-28, el pedido del dueno, verbatim:
   "quiero que me lea un articulo del ministerio del reino del 2011 llamado,
   Que tal si sale a predicar los domingos? y no sabe q hacer quiero q puede
   prepruducir o leer cualquier cosa de las web jw.org o wol.jw.org"

L2 2026-11-28. Lo que ya existia y lo que falta. El puente solo sabe leer
   cuatro cosas concretas (`read_watchtower`, `read_workbook`,
   `read_book_study`, `read_weekly_bible_reading`, mas `read_bible`), cada
   una con su propio camino a wol. No habia forma de buscar por nombre.
   Lo que si existe y se reusa: `/es/wol/d/r4/lp-s/<id>` para traer un
   documento, `ParseBookChapter` y `ParseStudyArticle` para convertirlo en
   `Reading`, y el `Reader` para hablarlo por piezas.
   Comprobado antes de escribir codigo: el indice local del MCP confirma el
   articulo (`km_S_201105/3`, Nuestro Ministerio del Reino de mayo de 2011),
   la busqueda de wol lo encuentra y el documento 202011166 es el articulo
   mismo. Los HTML reales quedaron como fixtures en `puente/testdata/`.

L3 2026-11-28. El dueno pidio "usa a codex" y despues "que dice codex".
   Codex no habia arrancado: fallo en seco con
   `The 'gpt-6.1-sol' model is not supported when using Codex with a ChatGPT
   account.` Probados uno por uno, solo `gpt-6-luna` funciona; `gpt-6.1-sol`,
   `gpt-6-astra` y `gpt-6-terra` dan el mismo rechazo, y esos cuatro son los
   unicos nombres que aparecen en la configuracion de Codex. La tabla del
   skill `codex-delegate` recomienda sol y astra, asi que esta equivocada
   para esta cuenta.
   Error propio del mismo incidente: mi vigilancia esperaba que el nodo
   pasara a IDLE, asi que un nodo que nunca arranco se veia igual que uno
   trabajando. El fallo solo estaba en su panel.
   Con Luna se recorto el encargo a T1 y T2 (parsing puro, con fixtures y
   pruebas escritas antes) y T3 se quedo conmigo.
   Verificado por mi, no por su informe: fixtures intactos byte a byte, mis
   aserciones intactas, nada mas tocado en el arbol, suite completa 19,5 s,
   `vet` limpio, y sobre todo la lectura impresa pieza por pieza, que es lo
   que descubrio el defecto de las preguntas. Borre su test de depuracion
   mio y sus rutas temporales (`/tmp/libreecho-gocache.*`,
   `/tmp/libreecho-wol-fixture-backup.*`).

L4 2026-11-28. Lo que la prueba contra el sitio real descubrio y ninguna
   prueba con fixture podia: los signos de interrogacion rompen la busqueda
   de wol. Medido el mismo dia: `¿Qué tal si sale a predicar los domingos?`
   devuelve 0 resultados y las mismas palabras sin signos devuelven 3. El
   fixture pasaba porque lo baje sin signos, y el dueno (y el modelo) dicen
   la frase con signos, mas ahora que el prompt le pide escribirlos. `wolQuery`
   los quita, junto con las comillas; los acentos se quedan, que esos si
   funcionan.
   La prueba en vivo (`TestWOLLiveFindsTheOwnersArticle`, se salta sin
   `WOL_LIVE=1`) ahora pasa contra wol.jw.org: documento 202011166, ref
   "km 5/11 pág. 2 - Ministerio del Reino 2011", 4 piezas.
   Segunda vez en la misma sesion que un falso le da la razon al cliente y
   solo el sistema real descubre el error: la primera fue `askToListen` sin
   `args`.

L5 2026-11-28. El dueno probo por voz y el log dio las dos cosas de golpe.
   Lo que funciona: el seguimiento de conversacion, dos veces seguidas
   (`follow-up: armed` -> `listening for the answer` -> llego su respuesta
   sin palabra de activacion).
   Lo que fallo: `wol find "que tal si sale a predicar los domingos"
   (Ministerio del Reino 2020): wol: nothing found`. El titulo llego perfecto
   y el año llego 2020. El filtro de año era mio y era duro, asi que tire el
   resultado correcto. Arreglado en S5/T5.
   Tambien quedo visible que en el primer intento el modelo pregunto el
   titulo exacto en vez de llamar a la herramienta, y despues mando
   `query="del dos milonce"`, basura del reconocedor. Con el reintento sin
   año, el segundo intento (que si trajo el titulo bueno) habria funcionado.
   Sin resolver: la revision con DeepSeek no corrio (arranco y murio sin
   salida; habia otra sesion de gentle-shell ocupada con el proyecto
   fase1-drive). Nada de esta funcion esta revisado.

L6 2026-11-28. Segunda prueba de voz del dueno. Encontro el articulo y
   empezo a leerlo (`follow-up: armed, the bridge asked "Voy a leer ¿Qué tal
   si sale a predicar los domingos?, de Min…"`), pero se corto solo dos
   segundos despues. La causa fue mia y es de las que dan vergüenza: el
   titulo del articulo lleva signos de interrogacion, asi que mi detector
   creyo que el aparato preguntaba, abrio el microfono, agentd empezo a
   escuchar y el puente corto su propia lectura. Eso explica tambien "la
   mocha" que el dueno reporto antes de todo esto.
   Arreglado en S7/T6: el estado manda sobre el texto.
   El primer intento de esa misma noche fallo por otra cosa: el reconocedor
   mando "quetal si sale predicar los domingos" y wol no devuelve nada con
   una palabra inexistente (S6/T7).
   Tercera y cuarta vez en la sesion que el sistema real descubre lo que las
   pruebas no: aqui fueron los logs del aparato, no las pruebas, los que
   dieron las dos causas.

L7 2026-11-28. Tercer intento: el aparato leyo el articulo. El log y el
   mezclador lo prueban (ver T4). El arreglo de S7 hizo su trabajo: el
   microfono no se abrio y la lectura no se corto.
   En el intento previo de esa misma tanda el reconocedor mando "qué tal se
   sale predicar los domingo" ("se" por "si", "domingo" en singular) y no se
   encontro nada; tampoco llegaron publicacion ni año. No se puede saber
   cuantos reintentos hubo porque el error muestra la consulta original: se
   agrego un log con la consulta que de verdad se busco y cuantas palabras se
   quitaron. Sin desplegar todavia: el dueno estaba escuchando el articulo y
   reiniciar el puente le habria cortado la lectura.

L8 2026-11-28. Cuarto intento del dueno, y el primero que sale entero: pidio
   otro articulo ("la violencia", ¡Despertad! 1989) y el log muestra la
   conversacion completa funcionando. El microfono se abrio cuando el puente
   le pidio la publicacion y el año (el arreglo de S8 de voz-seguimiento) y
   NO se abrio al empezar a leer (S7). El mezclador confirmo la lectura:
   `{"state":"announcing","active":"announcement",...}`.
   El defecto que quedo a la vista: "la violencia" no encontraba nada. De ahi
   S8/T8, con la decision del dueno de preguntar en vez de adivinar.
   Nota de trabajo: no se desplego mientras el aparato leia, porque reiniciar
   el puente corta la lectura; se espero a que el mezclador quedara en
   `idle`.

L9 2026-11-28. Quinto intento del dueno, con otro articulo, y el fallo ya no
   estaba en el puente sino en como busca wol. Pidio "tras la huella de los
   incas" y no habia nada; el articulo existe y se llama "Tras las huellas
   de los incas" (plural). wol busca palabras completas: "huella" nunca
   encuentra "huellas".
   El puente no se habia equivocado al decir que no encontraba nada, pero
   repetir "¿De qué publicación y de qué año es?" tres veces no le sirve a
   nadie cuando el aparato tiene el articulo a un paso. De ahi S9/T9.
   Dato de camino: el indice local del MCP no tiene ese articulo, asi que la
   fuente fue wol, no el corpus del dueno.

L10 2026-11-29. Sexto intento del dueno, con otro tema. Dos lecturas salieron
   bien y el log las muestra enteras; tambien se ve el mecanismo de "no
   entendi" abriendo el microfono (`follow-up: armed again, the bridge did
   not understand`). El defecto nuevo fue leer una entrada del Indice (S10,
   T10). La funcion ya sirve para cualquier publicacion: en esta tanda leyo
   de ¡Despertad! 1990 y antes de ¡Despertad! 1989 y del Ministerio del Reino
   2011.

L11 2026-11-29. Septimo intento del dueno. El log muestra la busqueda amplia
   funcionando ("wol loose search: \"centrarse\", 40 results, offering
   \"Centrarse en los demas\""), y despues dos defectos, los dos del prompt:
   el parlante dijo en voz alta `read_jw con query="..."` dos veces, porque el
   prompt le ordenaba "llama a read_jw con lo que hayan dicho", y pregunto
   "¿Que quieres hacer con ese articulo ¿asi?", copiando el ejemplo
   "(¿asi?)". De ahi S12/T12. El turno perdido antes de eso fue el "si" a
   la oferta, que el modelo no supo leer: de ahi S11/T11, que ya no consulta
   al modelo para un si.
   Desplegado con el mezclador en `"state":"idle"` y `service.puente=running`.
   Verificado: `go test -race ./...` entero en verde (24,5 s), `go vet`
   limpio, compilacion ARM. De camino se arreglo una carrera vieja en el
   doble de pruebas de adbd (`adb_test.go`), que dejaba rojo todo
   `-race ./...` y habria tapado una carrera de verdad.

L12 2026-11-29. Octavo intento del dueno. Lo nuevo del log ya salio limpio:
   ninguna llamada dicha en voz alta y ningun "(¿asi?)". Quedaron dos
   defectos, los dos reales:
   - la oferta se dijo como "¿Quieres ¿Como puedo superar la muerte
     de alguien?", y antes la voz de la nube se habia negado con
     "Invalid text, only punctuation" en "¡Paz y seguridad!" (S13/T13);
   - la busqueda amplia ofrecio tres articulos que no tenian nada que ver,
     porque elegia la palabra mas larga ("superar") y le bastaba una palabra
     compartida. Buscando en el sitio real se vio por que: el pedido del dueno
     era la revista ¡Despertad! 2026 num. 1, cuyo indice son
     "¿Por que tantas personas se sienten solas?", "Centrarse en los
     demas", "Hacer buenos amigos" y "Encontrarle sentido a la vida"
     (q="ideas soledad"). Es decir que la oferta anterior, "Centrarse en los
     demas", era de la revista correcta, articulo equivocado. De ahi S14/T14.
   Verificado: `go test -race ./...` en verde (24,2 s), `go vet` limpio,
   compilacion ARM, prueba en vivo contra wol.jw.org, desplegado con el
   mezclador en `"state":"idle"` y `service.puente=running`.

L13 2026-11-29. Al comprobar S14 en el sitio real aparecio un problema que el
   log no mostraba todavia: sin el ano, el pedido del dueno es ambiguo de
   verdad, y wol devuelve primero el articulo de 2016. Ofrecer solo el
   primero convertia un "si" en el articulo equivocado, asi que la pregunta
   ahora nombra los dos (S15/T15). Desplegado con el mezclador en
   `"state":"idle"` y `service.puente=running`; `go test -race ./...` en
   verde (23,6 s) y `go vet` limpio.

L14 2026-11-29. "antes de seguir investiga en la red el problema q tenemos
   puede q esta la solucioin" (dueno, verbatim). La respuesta no estaba en
   ningun proyecto de terceros sino en la propia pagina de wol: el atributo
   `title` del campo de busqueda lista sus operadores. Medidos uno por uno
   contra el sitio real antes de usarlos (ver S16): el comodin sirve, el "o"
   no. De paso quedo documentado que jw.org tiene su propia API de busqueda
   (`https://b.jw-cdn.org/apis/search/results/S/all?q=...`, con un token
   anonimo de `https://b.jw-cdn.org/tokens/jworg.jwt`, confirmada con un 401
   "Token validation error" al pedirla sin cabecera). No se probo: mandar la
   cabecera `Authorization` quedo bloqueado por el clasificador de permisos y
   el dueno tiene que decidir si se prueba.

L15 2026-11-29. "sube los comits y mira los logs". Los 27 commits de
   `feat/tv-control` quedaron en el remoto (1d4d4ac..7a211fb). Al leer los
   logs aparecieron defectos ya corregidos, asi que comprobe el binario del
   aparato: `/data/libreecho/local/services/puente/puente` era del 29 a las
   06:11, contenia la cadena vieja "after dropping" y no tenia ni
   "wol search step" ni "signo de apertura". Es decir, los ultimos despliegues
   NO habian reemplazado el archivo y el dueno probo durante horas un binario
   viejo. Desde ahora el despliegue se verifica comparando el proceso con el
   archivo instalado:
     grep -ac "<cadena nueva>" /proc/$(pidof puente)/exe
     cmp -s /proc/$(pidof puente)/exe <ruta instalada>
   Respaldo del binario viejo: `puente.bak-2026-11-29-wol`. Tras instalar el
   build correcto y reiniciar: `service.puente=running`, `running=installed`.
   El unico defecto del log que ningun arreglo cubria era la llamada escrita
   con parentesis: queda en S17/T17.

L16 2026-11-29. "ya lo pedi otra vez, revisa los logs" (tras el despliegue de
   verdad). El log confirmo que el build nuevo corre: ya no aparece el
   "¿asi?" hablado ni la llamada a la herramienta leida en voz alta. Dos
   defectos nuevos salieron de ese log, los dos arreglados aqui: el titulo de
   una palabra que se leyo como respuesta (S18/T18) y la ceguera del log
   (S19/T19). Un tercer sintoma queda SIN resolver y sin causa probada: la
   misma pregunta repetida y transcripciones de una sola palabra ("¿a que te
   refieres con vasco", "¿a que te refieres con tener"). La ventana de
   respuesta son 30 s y el microfono lo abre agentd, no el puente, asi que la
   sospecha es el reconocedor; el registro de lo que oyo (S19) es lo que
   permitira decidirlo en el proximo intento.

L17 2026-11-29. "dile a opencode donde se equivoco para q trabaje en eso" y
   "y tambien quiero q tu mismo hagas tu investigacion a ver si encuentras la
   solucion comparado con el resto". Cuatro agentes (Claude, Codex con luna,
   Gentle Shell con DeepSeek, opencode) investigaron el mismo brief sin
   restricciones, mas mi propia investigacion escrita antes de leer la de
   ellos. Resultados en
   `scratchpad/investigacion-voz/`. Lo medido y verificado:
   - El modelo del reconocedor ES `surus-ai/zipformer-30m-es-rioplatense-
     streaming`, identificado por los tamaños exactos de los cuatro archivos
     (36 069 310 / 540 688 / 259 417 / 5 212). Su propia tarjeta publica
     20.10 % de WER en español general limpio contra 5.67 % en rioplatense:
     el aparato no escucha mal por configuracion, escucha mal por precision, y
     el dueño esta fuera del dialecto para el que se especializo.
   - Los hotwords de sherpa-onnx son campos de `OnlineRecognizerConfig` y
     exigen `modified_beam_search`; `libreecho-sttd` solo expone --socket,
     --model-dir y --threads, asi que no hay forma de activarlos sin parchear
     el daemon. Cambiar el directorio del modelo tampoco los habilita.
   - El micrófono del aparato: `Mic PGA Switch` On, `PGA Level Volume` 0 de
     0-95, AGC izquierdo y derecho Off, `ADC Level Volume` 24 de 0-64,
     `ADC_A Digital Volume` 88 de 0-104. Leido, nunca modificado.
   - Rechazado con evidencia: que el ejemplo literal de `wol_tools.go:296` sea
     un riesgo (es la respuesta de ayuda, que se lee a proposito, no el prompt
     del modelo), y que Moonshine sirva (es offline y no transducer, asi que
     no admite hotwords ni entra en este directorio).
   Pendiente de decision del dueño: autorizar la prueba de la API de jw.org
   (dos de los cinco fuimos bloqueados por el clasificador al mandar la
   cabecera `Authorization`) y autorizar una medicion de amplitud del
   micrófono, que graba su casa.

L18 2026-11-29. "ya funciona, revisa los logs, oye mia no funciona, ligo 2
   voces? sale un mensaje q dice atalaya 2004 no se porq".
   - La API de jw.org funciono en el aparato por primera vez:
     `jw search: "lo que esta pasando con el respeto", 18 results, 5
     candidates` y leyo "¿Que esta pasando con el respeto?" de ¡DESPERTAD!
   - Las dos voces: S22/T22.
   - "Oye Mia" no funciona. ESTA CONCLUSION FUE CORREGIDA EL 2026-11-30, ver
     L4 de odd/tasks/oye-mia-wakeword.md: deduje del NOMBRE del archivo que
     dentro estaba Alexa, y ese nombre lo exige la plataforma
     (`libreecho-waked.init`: "Only the folder's alexa_v0.1.onnx is used").
     El archivo del aparato pesa 859 KB, que es el modelo entrenado aqui
     (859383 bytes); el de Alexa pesa 854246. El modelo SI estaba instalado y
     cargado; la causa real es que no reconoce la frase dicha rapido ni pegada
     al mandato.
   - La "Atalaya 2004" no se pudo rastrear: el log cortaba la frase ofrecida
     a 60 caracteres. Subido a 200 para la proxima vez.
   - INCIDENTE CAUSADO POR MI, antes de esto: corri `tinycap` a mano para
     medir la ganancia del microfono y mate un `tinycap` creyendolo mio. Era
     el hijo de captura de `libreecho-micd` (`--capture-bin /sbin/tinycap`).
     Eso dejo `libreecho-waked` en `stopped` sin su socket, y el aparato dejo
     de responder al boton de accion, parpadeando tres veces en amarillo.
     Arreglado con `/etc/init.d/libreecho-waked.init start`. Nunca correr ni
     matar un `tinycap` en este aparato.
   - SEGUNDO ERROR MIO: reinicie el puente mientras el mezclador decia
     `"state":"announcing"`, cortandole una frase. La comprobacion del estado
     era informativa y no frenaba el despliegue; tiene que ser una condicion.

L25 2026-12-06. Desplegado en el aparato. Pedido del dueño: "dejemos todo
   limpio, comitea, despliega".
   - El binario que ya estaba compilado (`92dcffb`) es byte por byte el que
     sale de HEAD ahora: sha256 `48345e2b462d171a77dd376f6bc625ceae00d4650e0cdba649e1eae88bb03449`
     en las dos compilaciones.
   - `go vet ./...` limpio y `go test ./...` en `ok` antes de empujar.
   - Respaldo del anterior en el aparato:
     `/data/libreecho/local/services/puente/puente.bak-2026-12-06`
     (13402637 bytes, del 30 de noviembre). Rollback: `mv` ese sobre
     `puente` y `kill $(pidof puente)`.
   - El mezclador decia `"state":"idle"` inmediatamente antes del cambio, y
     esta vez como condicion que aborta, no como aviso (el error de L24).
   - Verificado despues: sha256 igual tras el push, `cmp` de
     `/proc/<pid>/exe` contra el instalado da `running=installed`, pid nuevo
     28069, `service.puente=running`, el log arranca con la voz Mia y el
     puerto 18080 contesta HTTP.
   - Lo que trae de nuevo este binario y el aparato no tenia: T23 (buscar
     con el titulo que dijo el dueño y corregir "misterio del reino").
     Falta su prueba en voz: la hace el dueño pidiendo un articulo por
     titulo.
