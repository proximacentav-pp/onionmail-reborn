# AGENT.md — памятка для ИИ-агентов

Этот файл нужен ИИ-агентам (и людям): после его прочтения вы должны
понимать, что это за проект, как он устроен, что нельзя ломать и как
проверять свои изменения. Пишите комментарии в коде на английском,
ответы пользователям — на русском.

## Что это

**OnionMail Reborn** — независимый форк OnionMail 1.12 (GPL-3.0+).
OnionMail — анонимная почта поверх Tor hidden services (SMTP/POP3,
встроенный HTTP, Java-бэкенд от upstream). Reborn добавляет:

- Go-CLI `om` (setup/TUI, status, voucher, controlport, ap);
- Go-веб-сервер `om-front` (веб-почта `/web`, админка `/admin`,
  проксирование встроенного HTTP-сервера OnionMail, темы, локализация);
- Go-CLI `om-voucher`;
- Docker-образ и сборку `.deb` для Debian.

Оригинальный Java-бэкенд **не форкается и не модифицируется** — он берётся
из непересобранного `onionmail_1.12.0-1_all.deb` (sha256 проверяется в
Dockerfile и `scripts/build-deb.sh`). Вся новая логика — в Go.

## Языки и структура

Единственный «исходный код истины» — **Go**. Устаревшие Python-прототипы
(`front.py`, `om.py`, `voucher.py`) удалены из репозитория по решению
владельца: они не использовались ни Docker-сборкой, ни `.deb`, а исторический
прототип веб-фронта был небезопасен (пароли реестра в открытом виде,
`ssl.CERT_NONE`). Не восстанавливайте их и не переносите логику из старых
коммитов в Go-код без явной необходимости.

```
cmd/om/            CLI: main.go (подкоманды), ap.go, controlport.go,
                   controlconnect.go, skiptor.go
cmd/front/         тонкая обёртка main.go -> internal/front.NewServer().Serve()
cmd/voucher/       выпуск/проверка voucher-кодов
internal/front/    весь веб-сервер:
                   server.go   — маршрутизация, сессии, прокси, лимиты, healthz
                   mail.go     — POP3/SMTP-клиенты (STLS/STARTTLS к loopback),
                                 разбор MIME, вложения, кодировки
                   admin.go    — админ-панель
                   pages.go    — рендер страниц веб-почты
                   assets.go   — CSS/JS-ассеты, темы
                   registry_crypto.go — AES-GCM шифрование паролей в registry.json
                   serverstats.go — метрики HTTP
                   controlgate.go — TCP-гейт на control port
internal/omcore/   omcore.go — конфиг OnionMail (servers.d/*.conf, core.conf,
                   http.conf), control port-клиент, состояние (state.json),
                   controltunnel.go — SSH-туннель к control port
internal/olang/    загрузка languages.json
internal/omtui/    TUI-меню `om setup` (Bubble Tea-стиль без зависимостей)
theme/             картинки для тем (CIEU/CIED_white/black, sun/moon.svg)
packaging/         systemd-юниты для .deb
scripts/build-deb.sh  сборка .deb (amd64/arm64)
entrypoint.sh      инициализация контейнера (см. ниже)
```

## Как запускается

### Docker
- `Dockerfile`: stage 1 собирает три Go-бинарника (golang:1.22, CGO=0),
  stage 2 — debian:bookworm-slim + JRE + tor + openssh-server; ставит
  оригинальный `.deb`; копирует seed-конфиги в `/opt/seed` (read-only);
  контейнер работает от **непривилегированного** пользователя
  `debian-onionmail` (USER в Dockerfile — не убирайте).
- `entrypoint.sh`: восстанавливает seed в томах, читает boot-env через
  `om __boot-env --raw`, настраивает один из трёх Tor-режимов:
  - `external` (USE_HOST_TOR=1): контейнерный tor выключен, ждём SOCKS хоста;
  - `internal`: пишем torrc с HiddenServicePort 25/110/80 → 20025/20110/18000;
  - `off`/`local`: только локальный SOCKS, onion — placeholder.
  При первом старте генерирует сервер (`onionmail --gen-servers`) с
  bootToken/master-паролем; затем политики (`om __apply` или sed), запуск
  `/bin/onionmail -M:server` и `om-front`.
- Порты внутри: SMTP 20025, POP3 20110 (TLS-required), upstream HTTP 18001,
  front 18000, control port 127.0.0.2:9010 (upstream) и 127.0.0.1:9010
  (гейт фронтa), SSH control 9011.
- `docker-compose.yml` использует `network_mode: host` (Tor хоста на
  127.0.0.1:9050); bridge-вариант — `docker-compose.bridge.yml` + WEB_BIND=0.0.0.0.

### .deb
- `make deb` → `scripts/build-deb.sh` собирает бинарники и упаковывает с
  systemd-юнитами (`packaging/`). Здесь сервис может работать от root —
  только в этой установке доступен SSH-ПортКонтроль (`entrypoint.sh`
  в контейнере печатает "requires root" и отключает его).

## Ключевые константы и инварианты (не ломать!)

- **Порты**: SMTP 20025, POP3 20110, upstream HTTP 18001, front 18000,
  control 9010/127.0.0.2, SOCKS 9050 (внутр. 19050).
- **Куки**: `omweb` (сессия, Path=/web, HttpOnly, SameSite=Strict),
  `omlang`, `omtheme`, `omcid`. Флаги не ослаблять.
- **Безопасность**: пароли в `registry.json` — только через
  `storeCredential` (AES-GCM, ключ `/etc/onionmail/registry.key`, префикс
  `v1:`). Не храните их открытым текстом в новых полях.
- **POST-защита**: все POST кроме `/logon.html` и `/web/login` требуют
  same-origin; для `/admin*` — строгая проверка (Referer/Origin обязательны).
- **Лимиты** (internal/front/server.go): `MaxBody` — обрезка тела письма в
  UI, `MaxFormBody` 320k — POST-формы, `MaxProxyBody` 10M — прокси.
- **Rate limiting** логинов: 10 неудач / 10 мин на client+IP и account,
  экспоненциальная задержка по аккаунту. Ключи в `loginKeys()`.
- **CSP** собирается из sha256 инлайновых скриптов (`scriptCSP()`) — при
  изменении JS в `cloudSwapBody` CSP обновится сам, но не добавляйте новые
  инлайновые скрипты мимо этого механизма.
- **Сессии в памяти**: рестарт front разлогинивает всех; пароли SMTP/POP3
  держатся в памяти сессии — это осознанный компромисс для проксирования
  в POP3/SMTP. Не персистируйте их на диск.
- `loopbackTLSConfig` использует `InsecureSkipVerify` — соединения идут
  только на 127.0.0.1; не включайте его для внешних хостов.
- Права: файлы реестра/ключей — 0600, каталоги sent/webmail — 0700.
- Не добавляйте прямые зависимости в `go.mod` без обсуждения — проект
  идёт только на стандартной библиотеке.

## Tor-режимы и адрес onion

- `TOR_MODE` выводится из `USE_HOST_TOR` (1→external, 0→internal), можно
  задать явно: `external` / `internal` / `off`.
- При недоступности Tor external падает в локальный режим (fallback).
- Placeholder-onion (35 случайных байт base32) генерируется только когда
  реальный адрес неизвестен; он не публикуется. Не пытайтесь превратить
  его в валидный v3-адрес — это заглушка по дизайну.

## Локализация

- Все строки пользовательских страниц — через `olang.Bundle` / `ctx.t()`,
  переводы в `languages.json` (5 языков: en, de, fr, ru, es).
- Страницы upstream переводятся regex-таблицей `translateVendorHTML` —
  при изменении разметки upstream сломается тихо; проверяйте на живом
  сервере.
- Новый текст на странице = добавить ключ во все 5 языков сразу.

## Версионирование

- Версия Reborn: `rebornX.Y[-Z]`, полный deb-версионный суффикс:
  `1.12.0+rebornX.Y-Z`. Текущая кодовая база: beta 0.6-4; `.deb` в корне —
  старее (0.6-1).
- Изменения — в `CHANGELOG.md` (Keep a Changelog). Коммит-сообщения должны
  описывать суть («Fix cp1252 decoding in webmail»), не «beta 0.7».
- `.deb`/скриншоты в git не коммитить — они для GitHub Releases.

## Проверка изменений

```bash
go vet ./...        # обязательно чисто
go test ./...       # тесты: base64, mail, registry_crypto, omcore, skiptor
gofmt -w <файлы>    # табы, стандартное форматирование
CGO_ENABLED=0 go build -o /tmp/om ./cmd/om            # сборка CLI
CGO_ENABLED=0 go build -o /tmp/om-front ./cmd/front   # сборка front
make deb           # если меняли scripts/ или packaging/
docker build .     # если меняли Dockerfile/entrypoint.sh
```

CI (`.github/workflows/ci.yml`) гоняет vet+test и docker build на каждый
push/PR — изменения должны проходить его без правок воркфлоу.

## Частые ловушки

- В `entrypoint.sh` много root/non-root ветвлений: контейнер всегда
  non-root, `.deb` — root. Изменяя один путь, проверьте второй.
- `internal/front/server.go` — единая точка маршрутизации; новый эндпоинт
  добавляется и в GET- и в POST-switch, не забудьте про adminHidden/
  adminEnabled-проверки для /admin*.
- При изменении разметки HTML-страниц (pages.go/assets.go) помните про
  CSP: инлайновые `<script>` запрещены, кроме прошедших через scriptCSP.
- Maildir/registry парсятся из текстовых конфигов upstream — формат строк
  `Key<TAB>Value`, не меняйте парсеры (`readOnion`, `controlCommand`).
- Тесты запускаются без сети и без root — не пишите тесты, требующие
  живого OnionMail.
