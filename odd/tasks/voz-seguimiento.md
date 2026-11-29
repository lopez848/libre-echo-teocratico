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
T4 [S1] desplegar en el Echo y probarlo con el dueno hablando — ruta inline.
    [ ] pendiente.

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
