# Seguimiento de conversacion por voz

Objetivo: cuando el puente contesta con una pregunta, el aparato vuelve a
escuchar sin palabra de activacion y entiende la respuesta como parte de la
misma conversacion.
Rama `feat/tv-control` (sigue al control de TV, que es donde aparecio).
Entrega `ask-on-risk`. Pruebas: `GOTOOLCHAIN=local
~/.local/share/go-echo/go1.27.4/bin/go test ./...` dentro de `puente/`.

## Specs

S1 El reporte del dueno, verbatim (2026-11-28):
   "algo q noto es q cuando el echo me hace una pregunta adicional a algo que
   le pregunte no queda escuchando la respuesta, por ejemplo le dije q
   habriera youtube y me pregunto en q tv y como no vuelve a escuchar no
   resibe la otra respuesta"
   Eligio el arreglo "Conversacion de verdad" sobre el atajo de un TV
   predeterminado: sirve para cualquier aclaracion, no solo los TV.

S2 Reabrir la escucha. Cuando la respuesta hablada de un turno de voz es una
   pregunta, el puente pide `{"v":1,"id":N,"cmd":"listen"}` en
   `/run/libreecho/wakeword.sock`, que es lo que hace el boton de accion
   (`buttond: action button started listening`). waked responde con el mismo
   envoltorio que los demas sockets: `{"v":1,"id":N,"ok":true,"data":{...}}`.
   Condiciones:
   - Solo despues de que el aparato termino de hablar. El mezclador de audio
     (`/run/libreecho-audio/status.json`, ya leido por `announceVoice`) es lo
     unico que ve las respuestas de agentd, porque corren en hijos de ttsd.
     Hay que esperar a que empiece a hablar y luego a un silencio sostenido,
     como ya hacen `tailSpeaker` y `Reader`.
   - Una sola vez por pregunta. Si nadie contesta, no se insiste.
   - Un fallo no rompe el turno: waked rechaza la peticion con el microfono
     silenciado (`buttond: microphone is muted; start listening refused`) y
     eso se registra, no se reintenta.
   - Solo en el camino de voz (el handler de agentd). Los comandos remotos por
     ntfy no abren el microfono de nadie.

S3 Recordar la pregunta. agentd manda un solo turno, sin historial
   (`{"model":...,"messages":[{"role":"system",...},{"role":"user",...}]}`), y
   el puente arma la conversacion con solo el sistema y ese turno, asi que la
   respuesta llegaria huerfana. El puente guarda el par (lo que dijo el dueno,
   la pregunta que contesto) y lo incluye como historial real en el turno
   siguiente si llega dentro de 30 segundos. Se consume una vez y vence sola.

S5 Seguir escuchando cuando no entiende (pedido del dueno el 2026-11-28:
   "ahora haz que siga escuchando cuando no entiende"). Las respuestas en
   que el puente dice que no entendio no llevan signo de interrogacion
   ("No te escuché bien.", "No entendí qué hacer con la música.", "No
   entendí la fecha del texto."), y son justo el momento en que el dueno va
   a repetir. Cuentan como pregunta para abrir el microfono.
   - El turno mal oido no destruye la pregunta que estaba contestando: se
     vuelve a guardar el par, porque el dueno repite la respuesta, no toda
     la conversacion.
   - Tope de 2 veces seguidas (`followUpMaxMisses`). Sin tope, un cuarto
     ruidoso dejaria el microfono abriendose sin fin. Entenderlo una vez
     borra la cuenta.

S6 Preguntas sin signos (reporte del dueno el 2026-11-28: "no quedo
   escuchando"). El modelo escribe preguntas sin los signos que el espanol
   pide, y el microfono no puede depender de su puntuacion. Del log del
   aparato: "dime qué artículo quieres escuchar y de qué fuente" y "quieres
   escuchar el estudio de La Atalaya o el estudio bíblico", las dos sin
   signo y las dos sin abrir el microfono.
   - Cuando faltan los signos deciden las palabras de arranque
     (`askingOpeners`).
   - Y se ataca la raiz: el prompt del sistema le pide al modelo que
     pregunte en una frase corta y con sus signos.

S8 La peticion puede estar en cualquier frase, no en la primera (reporte del
   dueno el 2026-11-28: "al hacer la primera pregun ella volvio a preguntar
   que le diera que publicacion y año si no me equivoco pero no abrio el
   microfono"). El log le da la razon cuatro veces: la respuesta
   "No encontré nada en jw.org con ese nombre. Dímelo de otra forma o dime la
   publicacion y el año." pide un dato y no armaba, porque la palabra de
   peticion esta en la SEGUNDA frase y solo se miraba el arranque del texto
   entero. Ahora se mira el arranque de cada frase. "que" sigue valiendo solo
   en la primera, porque en una frase posterior casi siempre es despedida
   ("Que descanses").
   Y se arregla la causa: ese texto del puente ahora es una pregunta con sus
   signos ("¿De qué publicación y de qué año es?"), para no depender de la
   heuristica.

S9 La conversacion corta tiene que sobrevivir su propio medio (del log del
   aparato, 2026-11-29). El puente le pregunto al dueno "¿cuál es el título
   exacto del artículo que quieres que reproduzca?" cuatro veces seguidas, y
   entre esas cuatro no hubo ni una busqueda. Se guardaba un solo
   intercambio, asi que en el tercer turno ya no estaba el titulo que el
   dueno habia dicho al principio.
   - Se guardan hasta 3 intercambios (`followUpMaxTurns`), los mas nuevos.
   - Leer la conversacion ya no la consume: la termina el turno que no
     pregunta nada (el handler la borra) o la ventana que se enfria.
   - Y el prompt le dice al modelo que no pregunte el titulo exacto ni pida
     confirmacion antes de buscar: `read_jw` ya contesta que encontro o que
     falta, y esa respuesta pregunta sola.

S4 Lo que no cambia. Un turno que no termina en pregunta no abre el
   microfono ni guarda nada. Las palabras de parada, los controles y la
   lectura en curso siguen igual que antes.

## Tasks

T1 [S2] pedir la escucha cuando el aparato dejo de hablar — ruta inline.
    [x] hecho. `puente/followup.go`: `askToListen` y `followUpListener`.
    RED: `undefined: askToListen`, `undefined: followUpListener`.
    GREEN: 6 pruebas, incluida la del hueco entre dos frases y la del
    rechazo de waked, con `-race` limpio.
T2 [S3] recordar el par y usarlo como historial — ruta inline.
    [x] hecho. `isQuestion` y `pendingQuestion` en el mismo archivo.
    RED: `undefined: isQuestion`, `undefined: pendingQuestion`.
    GREEN: 5 pruebas; la de `isQuestion` usa las preguntas reales del
    puente, que no terminan en signo.
T3 [S1 S4] engancharlo en el handler de voz — ruta inline.
    [x] hecho. `main.go`: el handler toma la pregunta pendiente antes de
    contestar y guarda la nueva despues, `answer` la manda como historial.
    RED: `unknown field pending in struct literal of type server`.
    GREEN: 5 pruebas sobre el handler, una de ellas prueba que el camino
    remoto (ntfy) no abre el microfono. Suite completa 19.9 s, `vet` limpio,
    cruzada a ARM.
T9 [S9] guardar la conversacion, no un intercambio — ruta inline.
    [x] hecho (2026-11-29). `pendingQuestion` pasa a tener `turns`,
    `history()` y `clear()`; `take()` desaparece. RED:
    `sent 4 messages, want the whole conversation`. GREEN: 3 pruebas nuevas
    del handler (la conversacion completa, el tope, y que un turno que
    termina la conversacion la borra) y las de `pendingQuestion` reescritas
    a la semantica nueva. `-race` limpio.
    Garantia que cambio a proposito: antes el par se consumia en el turno
    siguiente, ahora persiste mientras la conversacion siga viva. Lo que
    impide que un par viejo contamine un turno nuevo es el `clear()` del
    turno que no pregunta, mas la ventana.
T8 [S8] detectar la peticion en cualquier frase — ruta inline.
    [x] hecho (2026-11-28). RED: las tres frases del log daban
    `isQuestion = false`. Un detalle que costo un ciclo: `fold` borra la
    puntuacion, asi que las frases hay que cortarlas del texto original
    antes de normalizar. GREEN: incluye que "Son las ocho y media. Que
    descanses." sigue sin abrir el microfono.
T5 [S5] seguir escuchando cuando no entiende — ruta inline.
    [x] hecho (2026-11-28). `asksToRepeat`, `miss`/`heard` y el switch del
    handler. RED: `undefined: asksToRepeat`, `undefined: followUpMaxMisses`.
    GREEN: 5 pruebas, entre ellas la del tope y la de que la pregunta
    sobrevive al turno mal oido. Suite completa 21 s, `vet` limpio, `-race`
    limpio, desplegado.
T6 [S6] reconocer las preguntas sin signos — ruta inline.
    [x] hecho (2026-11-28). `askingOpeners` en `isQuestion`, mas la
    instruccion en `systemPrompt`. RED: las 6 frases del log y de la misma
    forma daban `isQuestion = false`. GREEN: la prueba pasa y las
    afirmaciones siguen fuera. Suite completa 21 s, `vet` limpio,
    desplegado.
T4 [S1] desplegar en el Echo y probarlo con el dueno hablando — ruta inline.
    [x] hecho (2026-11-28). El dueno hablo y la cadena completa quedo en el
    log del aparato:
    `follow-up: armed, the bridge asked "¿En cuál TV? Tengo configurado Sala
    y niños."` / `voice hold false` / `follow-up: listening for the answer` /
    `turn done in 1820ms` / `"Abriendo youtube en el TV de Sala."`
    Pregunto, esperó a callarse, abrio el microfono, oyo la respuesta sin
    palabra de activacion y actuo.

## Log

L1 2026-11-28, el reporte del dueno, verbatim:
   "algo q noto es q cuando el echo me hace una pregunta adicional a algo que
   le pregunte no queda escuchando la respuesta, por ejemplo le dije q
   habriera youtube y me pregunto en q tv y como no vuelve a escuchar no
   resibe la otra respuesta"

L2 2026-11-28. Diagnostico con evidencia del aparato. Son dos fallas
   apiladas, no una.
   Primera: nadie pide la escucha. agentd trae el mecanismo entero
   (`follow_up_pending`, `follow_up_listens`, `le_voice_pipeline_request_follow_up`)
   pero su contador esta en 0: nunca se disparo. Con el proveedor
   `openai-compatible` (nuestro puente) agentd solo lee `delta`, `content` y
   `finish_reason`, asi que no hay campo con el que el puente pueda pedirlo.
   La via que si existe es la del boton: `cmd:listen` en wakeword.sock.
   Segunda: aunque el microfono se abriera, el puente no entenderia la
   respuesta, porque arma la conversacion con solo el ultimo turno
   (`main.go`, `msgs := []chatMessage{{system}, {user}}`).
   El dueno eligio arreglar las dos ("Conversacion de verdad") en lugar del
   atajo de elegir un TV predeterminado.

L3 2026-11-28. Dos detalles que cambiaron el diseno al implementarlo.
   Primero, la pregunta real del puente es "¿En cuál TV? Tengo configurado
   la sala y niños." y NO termina en signo de interrogacion, porque el
   espanol lo abre. Una regla de "termina en ?" habria fallado justo en el
   caso reportado, asi que `isQuestion` busca el signo en cualquier parte y
   lo paga con algun microfono abierto de mas.
   Segundo, una pregunta corta se puede decir y terminar antes de la primera
   mirada al mezclador, asi que no oir nada no cancela el seguimiento: la
   pregunta ya se hizo. Y la espera mira tambien `tailSpeaker.Speaking()`,
   porque el resto de una respuesta larga se habla despues del SSE y el
   silencio de 2,5 s que el tail usa para arrancar seria tomado por el fin.
   Flags nuevos: `-wake-sock` (vacio apaga la funcion) y `-follow-window`.

L4 2026-11-28. Revision de riesgo con Gentle Shell (`nan/deepseek-v4-flash`,
   exit=0) sobre el commit 7598483, lentes riesgo y confiabilidad. Cinco
   hallazgos, los cinco comprobados contra el codigo y aceptados. Ninguno era
   una carrera de datos: `pending` y `follow` se escriben antes de
   `ListenAndServe` y `pendingQuestion` serializa su acceso. Eran de tiempo y
   de ciclo de vida, que es peor, porque abren el microfono cuando nadie lo
   pidio.
   1. La gorutina no se cancelaba nunca y no llevaba generacion, mientras su
      hermana `tailSpeaker` muere en cada turno nuevo. Si el dueno decia
      "para" despues de una pregunta, el turno nuevo no creaba otra escucha,
      pero la vieja seguia viva, tomaba el "Listo, la detuve" por el habla de
      su propia pregunta y abria el microfono segundos despues de que le
      pidieran callarse. Ahora el servidor guarda el cancel del que espera y
      `stopFollow` lo mata junto a `s.tail.Cancel()`.
   2. Un error al leer el mezclador contaba como silencio (`err == nil && on`
      y despues `quiet += Poll`). El `waitSilence` que ya existia aborta en
      ese error desde siempre (`longreply.go`): un estado que no se puede
      leer no prueba que el aparato este callado. Si audiod se reinicia
      durante una pregunta larga, el microfono se abria mientras la pregunta
      sonaba y grababa la pregunta misma. Ahora aborta.
   3. La espera no tenia tope. La lectura se reanuda justo despues de la
      pregunta (`svc.Reader.ResumeIfUntouched`) y habla minutos con pausas de
      700 ms, que nunca llegan a los 3 s de silencio: la escucha quedaba
      colgada toda la lectura y abria el microfono en un momento cualquiera,
      con la pregunta ya vencida. Campo `Limit`, 90 s.
   4. La ventana de 30 s se medi­a desde que se escribia la respuesta, no
      desde que se acababa de hablar, asi que una pregunta larga vencia antes
      de que el microfono se abriera: justo el fallo que esta funcion existe
      para arreglar. `arm()` reinicia el reloj cuando waked acepta.
   5. `StartWait` de 4 s era menor que los 15 s que el resto del puente da al
      mismo primer audio (el sintetizador de la nube solo ya tiene 6 s). Un
      primer audio tardio abria el microfono antes de que la pregunta
      sonara, y el aparato se grababa a si mismo. Ahora son 15 s, y cambio
      tambien el criterio: si nunca se oyo la pregunta, el microfono NO se
      abre. Oirla es la unica prueba de que se hizo. Eso contradice la
      decision de L3, que se tomo sin saber el presupuesto del resto del
      puente; la prueba `TestFollowUpAsksWhenNoSpeechWasSeen` se volvio
      `TestFollowUpNeverOpensWhatItNeverHeard`.
   Se quito `clear()`, que quedo sin llamadores. Dos cosas que el revisor no
   pudo confirmar y por eso no reporto: que hace waked con un segundo
   `listen` mientras ya escucha, y si audiod escribe su status de forma
   atomica; su codigo no esta en este repositorio.

L5 2026-11-28. El dueno probo y no funciono: "ya probe sigue sin funcionar
   despues de repreguntar ella no queda esperanod respuesta".
   El log no tenia ni una linea `follow-up:`, porque solo registraba los
   fallos de la espera, no la decision: el camino feliz era invisible. Eso se
   arreglo primero (una linea por turno de voz diciendo si se armo o no, con
   los primeros 60 caracteres de la respuesta del aparato) y se agrego
   `-wake-test`, que pide la escucha una vez y sale.
   Con esa herramienta el aparato dio la causa de inmediato:
   `wake-test: wakeword listen: malformed request`. waked NO acepta
   `{"v":1,"id":N,"cmd":"listen"}`. Exige `args` como objeto. Comprobado en
   el aparato con un programa de sondeo (`status` sin args: malformed;
   `status` con args: ok; `listen` sin args: malformed; `listen` con
   `args:{}`: `{"listening":true}`; `args:null`: malformed; sin `v`:
   malformed).
   La leccion es la misma que quedo escrita para el Chromecast en
   `tv-control.md`: un aparato falso en una prueba le da la razon a lo que el
   cliente supone. Las 6 pruebas de `askToListen` pasaban porque mi falso
   aceptaba cualquier cosa. Ahora el falso exige `args` y `v` como el real,
   lo que reprodujo el fallo (RED) antes del arreglo.
   El log del puente tambien descarto una hipotesis: `after silence: starting
   after 14831ms` termina por silencio sostenido y no por agotar los 15 s, asi
   que el mezclador SI ve el habla de agentd y el criterio de L4.5 (exigir
   oir la pregunta) no es lo que lo rompia.

L6 2026-11-28. Funciona en el aparato real, con el log como prueba (ver T4).
   Dos cosas que el log deja ver y que no son parte de S1:
   Primera, un turno anterior contesto "No te escuché bien." y el seguimiento
   no se armo, porque esa frase no lleva signo de interrogacion. Es correcto
   segun S2 pero discutible: cuando el aparato no entendio, lo natural es
   que siga escuchando. Queda anotado, sin implementar: no lo pidio nadie.
   Segunda, el log guarda ahora los primeros 60 caracteres de la respuesta
   del aparato en cada turno de voz. Entro como herramienta de diagnostico
   porque la primera prueba fallida no dejo rastro; se puede quitar cuando el
   dueno lo pida.

L7 2026-11-28. El dueno confirmo que dijo "sala", asi que el TV elegido fue
   el correcto y no hay defecto ahi. Y pidio lo anotado en L6: "ahora haz
   que siga escuchando cuando no entiende" (S5, T5).
   Dos decisiones que no estaban en el pedido y se tomaron por riesgo:
   el tope de 2 intentos seguidos, porque un cuarto ruidoso dejaria el
   microfono abriendose sin fin; y conservar el par de la pregunta cuando el
   turno no se entiende, porque si no el dueno repetiria "sala" y el modelo
   ya no sabria de que.
   Otra vez fueron mis falsos los que fallaron, no el codigo: dos pruebas
   nuevas fallaron porque el aparato falso compartia el contador de "esta
   hablando" entre turnos y del segundo en adelante nunca hablaba. Ahora
   habla a rafagas, como el real.

L8 2026-11-28. El dueno: "no quedo escuchando y cuano lo pregunta es muy
   larga la mocha". Son dos cosas.
   La primera la explico el log: las dos respuestas que no armaron el
   seguimiento eran preguntas sin un solo signo. Mi deteccion dependia de la
   puntuacion del modelo, que no es de fiar (S6, T6).
   La segunda, el corte de las preguntas largas, no se puede atribuir
   todavia. `tailSpeaker.Speaking()` esta activo desde `Start` hasta el
   final, espera incluida, asi que la escucha de seguimiento no abre el
   microfono mientras la cola este pendiente y no es ella la que la corta.
   Lo que si pasa: una respuesta mas larga que `agentdReplyMax` (560) se
   dice en dos voces, agentd la primera parte y el puente el resto, y
   cualquier turno nuevo cancela ese resto (`s.tail.Cancel()`). Falta el
   dato: se agrego `long reply: N chars, M pieces the bridge speaks itself`
   al log para saber si la respuesta cortada venia partida. Pendiente de que
   el dueno repita una pregunta larga.

L9 2026-11-28. El dueno noto que cuando el puente le pedia la publicacion y
   el año, el microfono no se abria. Tenia razon y el log lo mostraba cuatro
   veces seguidas: mi deteccion mira el arranque del texto, y la peticion
   iba en la segunda frase (S8, T8). Es el mismo error de fondo que ya
   aparecio dos veces en esta funcion: colgar el microfono de la forma del
   texto en vez de de lo que el puente esta haciendo. Esta vez se arreglo por
   los dos lados, la deteccion y el texto.

L10 2026-11-29. El dueno pidio otra vez y el log mostro un bucle: la misma
   pregunta cuatro veces, sin una sola busqueda entre ellas. La causa no era
   el microfono (ese se abrio las cuatro veces) sino la memoria: un solo
   intercambio no alcanza para una aclaracion de tres turnos. De ahi S9/T9.
   Al final de esa misma tanda si funciono lo nuevo de la otra funcion:
   `follow-up: armed, the bridge asked "Encontré varios con ese nombre.
   ¿Quieres “¡Paz y seguridad!”…"`.
