# Control de TVs por voz (puente/tv)

Objetivo: que Mía prenda, controle y lance apps en los TVs de la casa por voz desde el Echo.
Rama: feat/tv-control (desde main d84f662). Test runner: `go test ./puente/`.
Delivery: ask-on-risk.

## Specs

S1. El puente lee la configuración de TVs de una bandera `-tv` con archivo JSON
    (`/data/libreecho/local/puente-tvs.json` por defecto); un archivo ausente o
    inválido deshabilita el feature sin romper el arranque.
S2. Se controla un Android TV por ADB directo sobre TCP (adbd), con claves de
    ADB del propio puente guardadas en `/data/libreecho/local/` (par retrospectivo:
    el arranque pedirá al usuario aceptar la TV una vez).
S3. Herramienta `tv_control` con acciones: abrir app (por nombre en español),
    pausar/reanudar, teclas (home, atrás, arriba/abajo/izq/der, OK), subir/bajar/
    silenciar volumen, prender/apagar la pantalla, listar apps.
S4. Si el usuario no nombra el TV y hay más de uno configurado, Mía pregunta cuál
    ("¿el TV de la sala o el de la habitación?"); con uno solo no pregunta.
S5. El texto de la herramienta y las respuestas habladas quedan en español neutro
    (mismo estilo que set_light).
S6. Protocolo ADB implementado en Go puro (sin depender de binario adb en el
    Echo), para valer también en el Fire TV.
S7. El Chromecast de la habitación ("Habitación principal", 192.168.1.233) entra
    por ADB si se puede habilitar; si no queda para una fase 2 por Cast (queda
    registrado como limitación confirmada del hardware).

S8. El Chromecast (y cualquier Android TV que no deje entrar ADB) se controla
    por el protocolo Android TV Remote v2, que no necesita opciones de
    programador: emparejamiento en el puerto 6467 con un codigo de 6 digitos
    que el aparato muestra en su pantalla, sesion de mandos en el 6466, ambas
    sobre TLS con certificado de cliente propio del puente. El certificado y
    su llave quedan en `/data/libreecho/local/` en modo 600 y valen para
    siempre: se empareja una sola vez.
S9. Cada TV del archivo de configuracion declara su transporte (`"transport"`:
    `adb` por defecto, `remote`). `tv_control` enruta teclas, volumen,
    encendido y abrir app al transporte del TV elegido. Lo que un transporte
    no puede hacer se dice con palabras, no se falla en silencio: por `remote`
    no existe listar o cerrar apps, porque el protocolo no lee los paquetes
    instalados.

## Tasks

T1 [S6] Verificar el protocolo de transporte ADB (fuente oficial) — inline.
    [x] Hecho: paquete de referencia adb_shell 0.4.4 (Apache/Google) Verificó:
    formato de 24 bytes <6I, CNXN/AUTH/OPEN/OKAY/WRTE/CLSE, AUTH token→firma
    RSA-SHA256→(línea RSAPublicKey de 524 bytes LE) sí aceptada.
T2 [S1,S2,S6] cliente ADB en puente/adb.go + clave + tv.go (config y resolución)
    [x] Hecho. Puente GREEN: handshake, firma exacta del token verificada con
    rsa.VerifyPKCS1v15, auth por RSAPublicKey, timeouts, con adbd falso
    (adb_test.go). Verificacion HARDWARE REAL (TCL 192.168.1.247): echo +
    getprop respondieron "hola-tcl / 12" sin ninguna interacción de la pantalla
    usando ~/.android/adbkey (la clave que esta PC ya tenía aceptada); la
    escritura en /data/misc/adb la bloquea SELinux pero no hace falta.
T3 [S3] Herramienta tv_control: JSON en toolSpecs, caso en el switch de
    tools.go, mapeo app-español→paquete, comandos hablados — inline.
    [x] Hecho: specs JSON (action abrir/cerrar/tecla/volumen), apps por
    tvApps + overrides del config + fragmento sobre pm list packages -3.
T4 [S4] Desambiguación de TV cuando hay varios — inline.
    [x] Hecho (pickHost): único TV no pregunta; varios sin nombre preguntan.
T5 [S5] prompt del sistema menciona tv_control — inline.
    [x] Hecho (main.go, en la lista de intenciones).
T6 [RESULTADOS] suite de tv (tv_test.go): pickHost, flujo abrir/cerrar con
    adbd falso, pregunta ambigua, inalcanzable, volumen x3 o silenciar,
    teclas prerender de pantalla (SLEEP/WAKEUP), accion/tecla desconocida,
    carga de JSON (ausente desactiva, erróneo reporta).
    [x] Hecho — go test ./puente TODO ok 7.0s (además de toda la suite
    preexistente sin regresiones).
T7 [S7] Emparejar del hardware real: TV de sala TCL (247) [x HECHO, aceptado
    con "Siempre permitir" y verificado desde el Echo, 6 comandos seguidos sin
    fallas tras el arreglo de la firma (L5)], Chromecast (233) [x Verificado:
    5555 cerrado → fase 2 por Cast], Fire TV [ ] pendiente: no apareció en la
    red; necesita que esté encendido o su IP (el mismo código ADB funcionará
    igual).
T8 [S2,S6] Firma ADB al contrato real de adbd (SHA-1 prehasheado) — inline.
    [x] Hecho (L5). RED: "crypto/rsa: verification error". GREEN: suite
    completa + 6 comandos reales en el TCL, 0 errores.

T10 [S8] protobuf minimo + certificado de cliente + emparejamiento (6467)
    en puente/atv.go — inline, pruebas con un servidor de emparejamiento falso.
    [x] Hecho, commit b750196. RED: los 5 tests sin compilar (undefined:
    atvRecv, atvSend, atvOuter...). GREEN: TestATVPairingSucceeds,
    RefusesCodeWithWrongCheckDigit, RejectsMalformedCode, ReportsDeviceError,
    CertificateIsCreatedOnceAndKeptPrivate. Reusa el codificador protobuf que
    riva.go ya tenia (pbVarint/pbString/pbInt) y solo agrega pbBytes y un
    lector; audioField de riva.go se dejo intacto porque no tiene pruebas.
    Risk: item 2 (crea y guarda una llave privada que da control del TV).
T11 [S8] sesion de mandos (6466): configure, set_active, start, ping/pong,
    teclas, volumen y abrir app por enlace — inline, pruebas con servidor falso.
    [x] Hecho, commit c0a2c27. RED: 9 tests sin compilar. GREEN: handshake,
    responde el ping solo, manda tecla con direccion, rechaza tecla sin numero,
    abre por enlace, respeta las features que el aparato no tiene, falla
    despues de que el aparato cuelga, no se cuelga si nunca abre la sesion, y
    atvKeyCodes cubre toda tecla hablada de tvKeys. go test -race limpio.
    Risk: item 4 (una goroutine lee mientras los mandos escriben).
T12 [S9] enrutar tv_control por transporte y cargar `"transport"` del JSON;
    arreglar el voseo de `tvHelp` (regla del dueno: nunca voseo) — inline.
    [x] Hecho, commit cc4754e. RED: 11 tests sin compilar. GREEN: carga del
    transporte (sin transporte = ADB), tecla, volumen repetido, abrir por
    enlace, avisa cuando no tiene el enlace, dice que no puede cerrar apps,
    inalcanzable, reusa la sesion (3 mandos = 1 sesion), la rehace cuando el TV
    la suelta, el enlace del config gana, y ninguna respuesta usa voseo.
    `tvHelp` resulto ser codigo muerto (ninguna llamada en todo el paquete) y
    ademas tenia voseo: se borro, y la prueba de voseo vigila lo que el puente
    si dice. Se agrego `-tv-pair` y `-tv-pair-code` para emparejar y salir.
    Diferencial: tv_test.go y adb_test.go no se tocaron y pasan igual; el
    camino ADB solo cambia por una rama que exige transport=remote, que ningun
    archivo de configuracion existente trae. Suite completa verde, vet limpio,
    compila para ARM (13.3 MB).
    Risk: item 3 (formato del archivo de configuracion), mitigado: los campos
    nuevos son opcionales y ausentes significan el comportamiento de antes.
T13 [S8] emparejar el Chromecast real y desplegar en el Echo — necesita al
    dueno frente a la pantalla para leer el codigo de 6 digitos.
    [x] hecho (2026-11-28). Emparejado con el mando
    `puente -tv-pair 192.168.1.233 -tv-pair-code <archivo> -tv-keys <dir>`:
    el dueno leyo `46888c` de la pantalla y la credencial quedo guardada.
    Prueba en vivo contra el aparato real (`puente/atvlive_test.go`, se salta
    sin `ATV_LIVE_HOST`): el Chromecast se identifica `model="Chromecast"` con
    `features=1001100011` (ping, tecla, encendido, volumen y enlace de app,
    exactamente lo que el cliente pide), obedecio `KEYCODE_HOME`, abrio
    `https://www.youtube.com` y siguio vivo pasado un latido. Desplegado en el
    Echo: credenciales en `/data/libreecho/local/atv-*.pem` modo 600, binario
    ARM nuevo (respaldo `puente.bak-2026-11-28`) y el Chromecast en
    `puente-tvs.json` como `{"name":"ninos","host":"192.168.1.233",
    "transport":"remote"}` (respaldo `puente-tvs.json.bak-2026-11-28`);
    `service.puente=running` tras el reinicio.
    Falta tambien verificar los enlaces de las apps que no son YouTube ni
    Netflix contra un aparato real antes de ponerlos en `links`.

## Log

L1 2026-11-27 pedido original verbatim:
   "quiero poder controlar mis tvs buscalos tienes las ip de ellas"
   (IPs de los TVs no estaban guardadas en ningún lado; se escaneó la red).
L1b 2026-11-27: usuario enumeró sus TVs: "Fire TV Stick/cubo, google crhomecast".
L2 2026-11-27: alcance elegido por el usuario: "el mayor control que se pueda",
   y re-escaneo con los TVs encendidos.
Hallazgos (verificados en la red 192.168.1.0/24):
   - TV de sala: TCL Google TV "TV de Sala familiar", 192.168.1.247
     (adb 5555 YA autorizado desde esta PC; puertos 8008 DIAL, 8009 Cast, 6466).
   - Habitación: Chromecast with Google TV "Eureka Dongle", 192.168.1.233
     (cast 8009, androidtvremote2; adb 5555 refused — ver S7).
   - Fire TV Stick/cubo: NO apareció en el re-escaneo (queda pendiente su IP;
     puede estar profundamente apagado o en otra red).
   - El resto de hosts son celulares/Ecos/impresora/aire (no TVs).
Próximo paso: T1 → T2.
L3 2026-11-27: prueba END-TO-END en hardware real con el cliente del puente
   (commit 010f709): KEYCODE_WAKEUP + monkey YouTube → el TV despertó y abrió
   YouTube ("Events injected: 1" ... "lanzado"). Commit de la unidad: 010f709.
   Previo a desplegar en el Echo: crear /data/libreecho/local/puente-tvs.json
   (ejemplo: [{"name":"Sala","host":"192.168.1.247"}]) y aceptar el diálogo de
   depuración en cada TV UNA vez (la primera conexión desde el Echo presentará
   su clave nueva). Chromecast 233 queda para fase 2 vía Cast; Fire TV se suma
   solo con su IP/aparecer en la red. Pendiente revisión de riesgo (RDD).
L4 2026-11-27 DESPLIEGUE en el Echo (biscuit, 192.168.1.211):
   - `go test ./...` en puente con la cadena parcheada: ok puente 7.060s,
     ok puente/hap 0.568s.
   - Binario ARMv7 construido con ~/.local/share/go-echo/go1.27.4
     (CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 -buildvcs=false), 13 MB.
   - Push a services/puente/puente.new → respaldo `puente.bak-20261127` →
     chmod 755 → mv → kill. El supervisor lo reinició: service.puente=running,
     pid 3272, log "puente listening on 127.0.0.1:18080".
   - Config creada: /data/libreecho/local/puente-tvs.json
     `[{"name":"Sala","host":"192.168.1.247"}]` (644). Sin error "tv:" en el log,
     así que cargó bien.
   - Clave ADB del puente generada sola en el primer uso:
     /data/libreecho/local/adbkey y adbkey.pub (600, root).
   - Prueba por el endpoint del puente (POST /v1/chat/completions con la clave
     del aparato, "prende el TV de la sala"): el modelo llamó la herramienta y
     el puente respondió "No alcanzo el TV de Sala."
   LIMITACIÓN CONFIRMADA: el TCL 192.168.1.247 estaba fuera de la red (ARP
   FAILED desde el Echo y desde la PC; ping 100% perdido en los dos). En
   reposo profundo el TCL suelta el Wi-Fi, así que ADB no puede prenderlo desde
   apagado: "prender la pantalla" solo sirve desde reposo con red activa. Si el
   TV tiene la opción de red en reposo, hay que activarla. No hay Wake-on-LAN
   en el puente (el paquete `wol.go` es la Biblioteca en Línea, no Wake-on-LAN).
   PENDIENTE para cerrar S2/S7: con el TV encendido, repetir la prueba y
   ACEPTAR UNA VEZ en la pantalla del TV el diálogo de depuración, porque el
   Echo presenta una clave nueva (la de esta PC no se copió a propósito).
   Rollback del puente: `cd /data/libreecho/local/services/puente && cp -p
   puente.bak-20261127 puente && kill $(pidof puente)`.
L5 2026-11-27 DEFECTO REAL encontrado al verificar en hardware, no era el TV:
   Síntoma: los comandos funcionaban unas veces y otras no ("No alcanzo el TV"),
   y una pausa de 45 s parecía "arreglarlo".
   Descartado con medición, no con suposiciones:
   - El TV estaba en la red y 5555 abierto en cada falla (ping 6.9 ms).
   - Sonda sin claves (solo CNXN, 15 conexiones seguidas): el TV contestó AUTH
     las 15 veces, así que adbd NO limita las conexiones seguidas.
   - El registro nuevo (L4) dio la pista exacta: el saludo llegaba hasta enviar
     la línea de clave pública y ahí el TV se quedaba callado, o sea que la
     FIRMA venía siendo rechazada siempre.
   CAUSA: `sign()` hacía SHA-256 del token y firmaba con DigestInfo de SHA-256.
   adbd verifica con `RSA_verify(NID_sha1, token, token_size, ...)`, y OpenSSL
   con NID_sha1 toma esos bytes como un resumen SHA-1 YA calculado. Fuente:
   adb_auth_host.cpp (`RSA_sign(NID_sha1, token, token_size, ...)`) y
   daemon/auth.cpp en AOSP. El token real medido en el TCL: 20 bytes, el tamaño
   de un SHA-1. La T1 del 2026-11-27 anotó "RSA-SHA256" y era incorrecto; la
   prueba TestADBAuthSignature verificaba nuestra propia firma contra nuestro
   propio SHA-256, así que el error no se veía.
   Por qué parecía intermitente: con la firma rechazada, cada comando caía en la
   ruta de la clave pública, que en Android pasa por el diálogo de la pantalla.
   Funcionaba solo cuando el sistema aprobaba la clave sin preguntar.
   ARREGLO (commit siguiente): firmar el token de 20 bytes tal cual
   (`rsa.SignPKCS1v15(..., crypto.SHA1, token)`), con guardia de tamaño.
   PRUEBAS: TestADBAuthSignature reescrito al contrato de adbd (RED observado:
   "crypto/rsa: verification error") y TestADBSignRejectsOddToken nuevo.
   go test ./... ok puente 7.199s, ok puente/hap. go vet limpio.
   HARDWARE: desplegado en el Echo; 6 comandos seguidos (volumen arriba,
   silenciar, inicio, abrir YouTube, pausa, volumen abajo) todos correctos, 0
   errores de TV desde el arranque, sin tocar la pantalla del TV, y el tiempo
   por comando bajó de 11-34 s a 0.8-2.4 s. En pantalla quedó
   com.google.android.youtube.tv. T7 cerrado para el TV de sala.
   Anotado, sin tocar: el puente abre una conexión ADB nueva por comando;
   guardarla abierta ahorraría el saludo de cada vez.
L6 2026-11-27: el dueño confirmó por su cuenta: "ya lo probe funciona bien".
   S1-S6 cerrados y verificados en hardware. Queda abierto solo T7 para el Fire
   TV (falta su IP o que aparezca en la red) y el Chromecast 233 por Cast en una
   fase 2. Rama feat/tv-control sin subir: subir y abrir PR es decisión suya.
T9 [RENDIMIENTO] Conexión ADB guardada por TV (el dueño pidió "lo mejor") — inline.
    [x] Hecho. El puente abría una conexión nueva por comando y pagaba el
    saludo completo, firma RSA incluida, cada vez. Ahora guarda una conexión
    por TV y la reusa.
    Para que reusar sea seguro hubo que cerrar bien cada stream, que antes no
    se hacía: `shell()` ahora contesta el CLSE (si no, adbd deja el stream a
    medio cerrar y sus restos caen en el comando siguiente) e ignora los
    mensajes que no van dirigidos a su propio id de stream.
    Reglas nuevas, una prueba cada una (todas RED primero por falta de `idle` y
    `closeAll`): TestTVReusesConnection (4 comandos, 1 solo saludo),
    TestTVReconnectsAfterDrop (el TV se cae: reconecta y el comando igual
    funciona, 2 saludos), TestTVDropsIdleConnection (una conexión parada más
    de `tvIdle` = 90 s no se reusa, porque un TV que se durmió suelta el socket
    sin avisar y detectarlo cuesta un timeout completo),
    TestTVSerializesCommands (6 comandos en paralelo a un TV no se pisan en el
    socket compartido; dos streams leyendo el mismo socket se robarían las
    respuestas).
    PRUEBAS: go test ./... ok puente 9.347s, ok puente/hap. go vet limpio.
    go test -race -run TestTV ok 2.186s, sin carreras.
    HARDWARE: desplegado en el Echo (respaldo puente.bak-pool); 7 comandos
    seguidos todos correctos, 0 errores de TV desde el arranque. Tiempo por
    turno 581-1582 ms contra 812-2387 ms antes del pool. Ojo con ese número:
    incluye la ida y vuelta al modelo, que es la parte más grande, así que el
    ahorro del saludo ADB es menor que la diferencia completa. La prueba
    limpia del mecanismo es TestTVReusesConnection: 1 saludo en vez de 4.

L7 2026-11-28: verificación tras el reinicio del Echo y barrido de red nuevo.
    Echo: `service.puente=running`, `/data/libreecho/local/puente-tvs.json`
    sigue con un solo TV (Sala, 192.168.1.247). E2E real: `POST
    /assistant/respond {"text":"abre YouTube en el televisor de la sala"}` →
    respuesta "Abriendo youtube en el TV de Sala." y en el TCL
    `mCurrentFocus=com.google.android.youtube.tv/...MainActivity`. El control
    de TV sobrevive al reinicio sin tocar nada.
    Barrido completo de 192.168.1.1-254 (ping + puertos 5555/8008/8009):
    12 hosts vivos. 5555 abierto en 247 (TCL), 208 (Samsung) y 154. El 154
    resultó ser el Moto G (`moto g stylus 5G`, motorola/denver_global), no un
    TV; con eso ya se pueden leer sus logs por ADB. Ninguna MAC de Amazon
    apareció: el Fire TV sigue fuera de la red, T7 queda igual.
    Chromecast 192.168.1.233: 8008 y 8009 abiertos, 5555 rehusado otra vez.
    Confirma S7: sin habilitar "Depuración por ADB" en su pantalla no hay ADB.

L8 2026-11-28: el Chromecast NO acepta ADB por red, confirmado, no es
    configuración. El dueño activó "Opciones de programador" y confirmó en
    pantalla "Depuración por ADB activada", y reinició el aparato (uptime bajó
    a 179 s). Evidencia:
      adb connect 192.168.1.233:5555 → Connection refused (antes y después)
      adb mdns services → vacío (tampoco anuncia depuración inalámbrica)
      barrido TCP 1-65535 en 233 → 6466 6467 8008 8009 8443 9000 9080 10001
                                   36479 38449; ningún puerto de ADB
      adb connect a 36479 y 38449 → falla, quedan `offline` (no son ADB)
    Causa (reportes de la comunidad): la actualización a Android 14 del
    Chromecast with Google TV bloquea el ADB por red. El único rodeo publicado
    es emparejar por depuración inalámbrica y correr `adb tcpip 5555`, que no
    sobrevive al reinicio: inútil para un puente que vive encendido.
    Camino que SÍ está abierto, verificado en vivo: el protocolo Android TV
    Remote v2, que no necesita opciones de programador ni ADB.
    `openssl s_client` a 6466 y a 6467 completa TLS 1.3 y el aparato presenta
    su certificado `dnQualifier = sabrina_prod_stable/sabrina/Chromecast,
    CN = atvremote/DC:E5:5B:B2:FF:20`. 6467 empareja (código de 6 dígitos en
    la pantalla), 6466 manda las teclas; el certificado de cliente queda
    guardado tras emparejar. Da teclas (flechas, OK, atrás, inicio), volumen,
    encendido y abrir apps por enlace, pero no tiene equivalente de
    `pm list packages`, así que "listar apps" no existe por ahí.
    S7 queda resuelto en su primera mitad: ADB imposible (hardware/firmware).
    La fase 2 debería ser Remote v2, no Cast: Cast solo lanza apps.

L9 2026-11-28: revision de riesgo de T10-T12 con Gentle Shell (deepseek-v4-flash,
    112 s, lentes riesgo y confiabilidad, solo lectura), por la regla del dueno
    de no usar subagentes de Claude como revisores. Seis hallazgos; cada uno
    comprobado contra el codigo antes de aceptarlo. Arreglados en 49e9aca:
    1. El de verdad: la sesion remota no podia notar un TV desaparecido.
       `listen()` leia sin plazo, `atvConnect` limpiaba el de la conexion y
       `send()` solo ponia plazo de escritura, asi que escribir en un socket
       medio muerto devolvia nil: cada mando contestaba "Listo." sin que pasara
       nada, horas, con una goroutine y un socket colgados por sesion muerta.
       El camino ADB ya lo resolvia con tvIdle=90 s. Valor del arreglo sacado
       del cliente de referencia: el aparato late cada 5 s y el cliente corta a
       los 16 (tres latidos perdidos), que es cuando el aparato tambien corta.
    2. `atvLoadCert` regeneraba el par de llaves si faltaba uno de los dos
       archivos, y como se escribe con O_TRUNC borraba el que sobrevivia: se
       perdia el emparejamiento que el TV recuerda, sin una linea de log.
       Ahora se niega y dice que hay que borrar los dos y emparejar de nuevo.
    3. `atvWaitForCode` tomaba el codigo que un intento anterior dejo en el
       archivo y fallaba con un codigo que nadie escribio. Solo cuenta lo
       escrito despues de empezar la espera.
    4. El lazo de emparejamiento ignoraba el contexto: un aparato que repite un
       paso dejaba `-tv-pair` corriendo para siempre.
    5. El error del directorio de claves nombraba `-tv-dir`, que no existe.
    Rechazado como cambio de codigo, documentado: un TV remoto cuyo host trae
    `:5555` marca el puerto de ADB. El revisor dijo que nada senala el puerto,
    pero `spokenRemote` registra el error de conexion, que trae la direccion
    con su puerto. Se deja el comportamiento (un puerto explicito manda) y se
    explica en el comentario de TV.
    El revisor no reporto `InsecureSkipVerify`, con el razonamiento correcto:
    el hash del emparejamiento ata el codigo de la pantalla a la llave publica
    del aparato. Tambien aviso que no pudo confirmar los numeros de campo del
    protobuf; esos salieron de polo.proto y remotemessage.proto oficiales.
    Pendiente de hardware (T13): un servidor falso le da la razon a lo que el
    cliente supone, asi que ninguna prueba contra el falso puede descubrir una
    discrepancia con el protocolo real. Eso solo lo prueba el Chromecast.

L10 2026-11-28. El dueno volvio y pidio emparejar el Chromecast. Lo que el
    aparato real enseno y ninguna prueba falsa podia: el protocolo esta bien
    leido. El emparejamiento en 6467 cerro al primer intento con el codigo de
    la pantalla, y la sesion en 6466 anuncio su propio juego de capacidades,
    `1001100011`, que coincide con lo que el cliente pide; el Chromecast
    obedecio una tecla y un enlace de app.
    Dos decisiones del dueno quedaron en el config. El nombre hablado es
    `ninos` y no `cuarto ninos`: `pickHost` empareja por substring en las dos
    direcciones, asi que `cuarto ninos` solo respondia a esa frase exacta,
    mientras `ninos` responde tambien a "el cuarto de los ninos".
    Consecuencia inevitable de tener dos TV: `pickHost` ya no tiene el atajo
    de un solo aparato, asi que "prende YouTube en el TV" sin nombre ahora
    pregunta cual de los dos.
    Queda pendiente la prueba de voz de punta a punta en el TV de los ninos y
    el Fire TV (T7), que sigue ausente de la red.
