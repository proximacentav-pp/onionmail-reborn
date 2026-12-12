<!-- lang: en -->
# OnionMail Reborn — Administrator Guide

`om guide` prints this text; `om guide ru`, `om guide de`, `om guide fr`,
`om guide es` print it in other languages.

## 1. What is inside

- **OnionMail 1.12 (Java)** — the original, unmodified backend: SMTP (port
  20025), POP3 (20110), built-in HTTP (127.0.0.1:18001) and the ControlPort
  (telnet-style, 127.0.0.2:9010).
- **om-front** — the web front on port 18000 (published as onion port 80):
  webmail `/web`, registration, themes, localization, the improved admin
  panel `/admin/…` and the proxy for the built-in HTTP pages.
- **om** — the administration CLI: `om setup`, `status`, `check`, `restart`,
  `ap`, `controlport`, `voucher`, `skip-tor`, `guide`.
- **Tor** — external (host SOCKS), internal (hidden service in the container)
  or off (local mode without onion).

## 2. Paths and ports (quick reference)

| What | Where |
|---|---|
| om state | `/etc/onionmail/om.json` |
| Server config | `/etc/onionmail/servers.d/1-<NICK>.conf` |
| Service (admin) password | `/etc/onionmail/.service_pass` |
| Control port config | `/etc/onionmail/control.conf` |
| Encrypted ControlPort keys/config | `/etc/onionmail/ssh/` |
| Mailbox storage | `/var/onionmail/<NICK>/` |
| Sysop credentials (first start) | `/var/onionmail/<NICK>/sysop.txt` |
| Webmail registry (encrypted) | `/var/lib/onionmail/webmail/registry.json` |
| Server statistics history | `/var/lib/onionmail/webmail/server-history.jsonl` |
| Logs | `/var/log/onionmail/` |
| Ports | SMTP 20025, POP3 20110, front 18000, HTTP backend 18001, ControlPort 9010, SSH control 9011 |

## 3. Admin panel login and passwords

- The **login** of the server administrator is the **NICK** (hidden server
  name). Change it in `om setup` → `1. Main` → `Hidden name (NICK)`,
  `2. Admin access` → `Admin login (NICK)`, or `8. ControlPort` → `Login
  (NICK)`. After **Save** the config file, mail directory and hidden service
  directory are renamed immediately; the Java server itself applies the new
  name after `om restart` (the container restarts).
- The **admin password** (`om ap passwd`, or `om setup` → `2. Admin access` →
  `Admin password`) is the service password. It is stored in
  `/etc/onionmail/.service_pass` and as `PassWD` in the server config, and it
  authenticates `server <NICK> <password>` on the ControlPort.
- The web **Logon page** (`/logon.html`) is the upstream sysop/admin login:
  it authenticates with the mailbox login and the **POP3 password** (not the
  SMTP password). The sysop credentials created at first start are in
  `sysop.txt` — keep them offline.
- Panel availability: `om ap enable|disable` turns the login on/off,
  `om ap hide|show [--enable]` hides/shows the menu entry, `om ap data
  stats|server|net` prints dashboard numbers in the terminal.

## 4. `om setup` — what each section does

Values are written to the config files when you press **Save** (or `Ctrl+S`,
or "Save and exit" on `Ctrl+C`). Settings that the Java server reads at
startup take effect after `om restart`; front-only settings (theme, captcha,
panel) apply within seconds.

1. **Main** — display name, onion address (`Get from daemon` reads it from
   Tor), NICK, LANG, relay mode.
2. **Admin access** — login (NICK), admin password, enable/disable the panel,
   admin CAPTCHA.
3. **Limits** — inbox message count, message size, mailbox size, mailing
   lists, recipients, spam list, debug, auto-delete read messages,
   EXIT/ENTER mode, voucher logging.
4. **Server friends** — friendly onion servers (written to `feed.conf`).
5. **Registration** — CAPTCHA, voucher requirement, voucher manager,
   exit-login settings.
6. **Tor** — mode (external/internal/off), addresses, bridges, status, log,
   restart. Saving this section (re)starts Tor automatically.
7. **Design** — default theme, showing onionmail-reborn in the About page (Yes/No, default Yes), big/small logos.
8. **ControlPort** — see the next section.

## 5. ControlPort and "encrypted telnet"

The ControlPort is the telnet-style admin interface of OnionMail on port
9010. Connect with `om controlport connect` (built-in client, `Ctrl+A` —
help, `Ctrl+]` — exit) or manually: `telnet 127.0.0.1 9010` inside the
host. Login: `server <NICK> <password>` (the service password, see section
3); `su <RootPass>` for root commands (RootPass is in `control.conf`).

**Encrypted telnet** is the same ControlPort wrapped in an SSH tunnel — the
upstream protocol has no TLS of its own:

- an sshd starts on `127.0.0.1:9011` (loopback only), config in
  `/etc/onionmail/ssh/sshd.conf`;
- a tunnel forwards a local port to `127.0.0.1:9010` and SSH encrypts the
  traffic: `ssh -p 9011 -N -L 9010:127.0.0.1:9010 om@127.0.0.1`, then
  `telnet 127.0.0.1 9010`;
- the built-in client (`om controlport connect --encrypted` or
  `Connect via encrypted telnet` in `om setup`) opens the tunnel itself with
  its internal key;
- authentication: **password** — a dedicated SSH password, separate from the
  root password (`om controlport ssh-pass --show` / `--set`), or **key** —
  add your public key in section 8 (algorithms: ed25519, RSA 2048/3072/4096,
  ECDSA P-256/P-384/P-521). The built-in client always uses its internal key.
- Since the current version, `om setup` **Save** and all `om controlport …`
  commands start/reload sshd automatically — no container restart needed for
  the encrypted port itself (key/auth/algorithm changes still apply at once,
  but a changed port or user needs `om restart`).
- Requires root: in the Docker container it is unavailable (the container
  runs as a non-root user); it is intended for `.deb` installations.

## 6. Statistics — where to look

- **`/admin/index.html`** — users, mailbox sizes, disk, uptime, version.
- **`/admin/server.html`** — disk usage and HTTP status charts (2xx / 403 /
  4xx / 5xx) over time. The front writes a sample every **15 minutes** to
  `server-history.jsonl`; the ↻ Refresh button records the current counters
  immediately. Ranges: 15 minutes … all time; long ranges are aggregated
  into larger buckets.
- **`om ap data stats`** — disk and user snapshot; **`om ap data server`** —
  the latest 15-minute sample (`--update` forces a new one); **`om ap data
  net`** — friends and exit lists. Add `--last` for a single-line output.
- **ControlPort `stat`** (telnet) — Java server counters: Messages-In,
  Messages-Out, UpTime and others.
- The Java backend also writes its own CSV statistics to
  `/var/log/onionmail/<NICK>-stats.csv` (`StatFile`) and binary counters to
  `<NICK>-stats.dat` (`BinStatFile`).

## 7. Vouchers

`om voucher --gen --days N` (prints a code), `om voucher --rm CODE`,
`om voucher --ls`. Or `om setup` → `5. Registration` → `Voucher manager`
(G — generate, D — delete, T — copy, S — save). "Require vouchers" makes
registration impossible without a valid code.

### 7.1 Creating a mailbox from the CLI

`om user new --name NAME [--exit-name EXIT] [--passwd]` creates a mailbox
directly from the command line. Without `--passwd` the server generates both
passwords; with `--passwd` you type the POP3 and the SMTP password
interactively (hidden input, confirmation, three attempts, POP3 first, then
SMTP). The minimum password length is the one the backend enforces
(`PasswordSize`, see `/etc/onionmail/filesystem.conf`; default 24, the
shipped configuration sets 39) and is shown in the prompt. When stdin is not a terminal (a pipe, or the closed stdin of
`docker exec` without `-i`) two plain lines are read instead, POP3 first,
then SMTP; if no input arrives at all the command prints a hint about
`docker exec -it` instead of failing with `EOF`. `--exit-name` sets the exit username (the part before
`@<exit-domain>`): the best exit server is picked (`bestexit`), an alias is
created when the exit name differs from the mailbox name, and a VMAT address
(`vmatreg exit@<domain>`) is registered for clearnet mail. Without
`--exit-name` the mailbox cannot send or receive clearnet mail. The command
prints every credential: `username`, `exit-username`, `exit_name`
(the full clearnet address `exit@<exit-domain>`), `POP3pass`,
`SMTPpass`, `email` (`name@<server>.onion`), `email-VMAT`
(`name@<exit-domain>`) and, after a successful VMAT registration,
`VMATpass`. The mailbox can sign in at `/web` right away: the webmail stores
the credentials on the first successful login.

`--exit-server SERVER` overrides the automatic choice: the VMAT address is
registered on the given exit server domain instead of the best one.

### 7.2 Deleting a user from the CLI

`om user rm NAME` first asks `Y/N`. Only `y`/`Y` (or "yes"/"да") proceeds;
any other answer - including EOF from a script - aborts without touching
anything. After confirmation all the user's data is deleted: the
server-side mailbox (`deluser` wipes the encrypted mailbox database, its
index, the property file and the spam list), the exit alias registered via
`--exit-name`, the webmail sent-message store
(`/var/lib/onionmail/webmail/sent/NAME.json`) and the local registry
entry.

### 7.3 Mailbox size statistics

`om user stat NAME` prints how much space the user's mail takes, split
into incoming (POP3 STAT done with the password stored in the webmail
registry) and outgoing (the webmail sent store). Without NAME the command
prints the TOP of the biggest mailboxes - 10 positions by default.
`--max N` limits the TOP to N positions (1..99999); `--max -1` removes
the limit.

## 8. Restart, checks, troubleshooting

- `om restart` — applies saved settings: the OnionMail server restarts (in
  Docker the whole container restarts).
- `om status` — current state and a `sync:` line showing whether `om.json`
  matches the live config.
- `om check` — validates the configuration and the torrc.
- Logs: `/var/log/onionmail/` — `apply.log` (config write errors),
  `sshd-control.log` (encrypted ControlPort), `tor.log`, `start.log`.
- Health: `curl http://127.0.0.1:18000/healthz` and `/healthz/full`.
- Keep `sysop.txt`, `keyblock.txt` and `.service_pass` offline and private.

----
<!-- lang: ru -->
# OnionMail Reborn — руководство администратора

`om guide` выводит этот текст; `om guide ru`, `om guide de`, `om guide fr`,
`om guide es` — на других языках.

## 1. Что внутри

- **OnionMail 1.12 (Java)** — оригинальный немодифицированный бэкенд: SMTP
  (порт 20025), POP3 (20110), встроенный HTTP (127.0.0.1:18001) и Порт
  Контроля (telnet-протокол, 127.0.0.2:9010).
- **om-front** — веб-фронт на порту 18000 (публикуется как порт 80 onion):
  веб-почта `/web`, регистрация, темы, локализация, улучшенная админ-панель
  `/admin/…` и прокси встроенных HTTP-страниц.
- **om** — CLI администратора: `om setup`, `status`, `check`, `restart`,
  `ap`, `controlport`, `voucher`, `skip-tor`, `guide`.
- **Tor** — внешний (SOCKS хоста), внутренний (hidden service в контейнере)
  или выключенный (локальный режим без onion).

## 2. Пути и порты (кратко)

| Что | Где |
|---|---|
| Состояние om | `/etc/onionmail/om.json` |
| Конфиг сервера | `/etc/onionmail/servers.d/1-<NICK>.conf` |
| Сервисный (админский) пароль | `/etc/onionmail/.service_pass` |
| Конфиг Порта Контроля | `/etc/onionmail/control.conf` |
| Ключи/конфиг шифрованного Порта Контроля | `/etc/onionmail/ssh/` |
| Хранилище почты | `/var/onionmail/<NICK>/` |
| Данные sysop (первый старт) | `/var/onionmail/<NICK>/sysop.txt` |
| Реестр веб-почты (зашифрован) | `/var/lib/onionmail/webmail/registry.json` |
| История статистики сервера | `/var/lib/onionmail/webmail/server-history.jsonl` |
| Логи | `/var/log/onionmail/` |
| Порты | SMTP 20025, POP3 20110, front 18000, HTTP-бэкенд 18001, Порт Контроля 9010, SSH 9011 |

## 3. Логин админ-панели и пароли

- **Логин** администратора сервера — это **NICK** (скрытое имя сервера).
  Меняется в `om setup` → `1. Основные` → `Hidden name (NICK)`,
  `2. Админ-доступ` → `Admin login (NICK)` или `8. ControlPort` → `Login
  (NICK)`. После **Save** конфиг, каталог почты и каталог hidden service
  переименовываются сразу; сам Java-сервер применит новое имя после
  `om restart` (контейнер перезапускается).
- **Пароль админа** (`om ap passwd` или `om setup` → `2. Админ-доступ` →
  `Admin password`) — сервисный пароль. Хранится в
  `/etc/onionmail/.service_pass` и как `PassWD` в конфиге сервера; им
  авторизуется `server <NICK> <пароль>` на Порту Контроля.
- Веб-страница **Logon** (`/logon.html`) — upstream-вход sysop/администратора:
  аутентификация по логину почтового ящика и **POP3-паролю** (не SMTP).
  Данные sysop, созданные при первом старте, лежат в `sysop.txt` — храните
  их офлайн.
- Управление панелью: `om ap enable|disable` включает/выключает вход,
  `om ap hide|show [--enable]` скрывает/показывает пункт меню, `om ap data
  stats|server|net` выводит цифры панели в терминал.

## 4. `om setup` — что в каждом разделе

Значения записываются в конфиги по нажатию **Save** (или `Ctrl+S`, или
«Save and exit» при `Ctrl+C`). Настройки, которые Java-сервер читает при
старте, вступают в силу после `om restart`; настройки только фронтa (тема,
капча, панель) применяются за секунды.

1. **Основные** — отображаемое имя, onion-адрес («Get from daemon» читает его
   у Tor), NICK, LANG, режим relay.
2. **Админ-доступ** — логин (NICK), пароль админа, включение панели, капча
   админки.
3. **Лимиты** — число писем, размер письма и ящика, списки, получатели,
   спам-лист, debug, авт удаление прочитанных, EXIT/ENTER, лог ваучеров.
4. **Друзья сервера** — дружественные onion-серверы (пишутся в `feed.conf`).
5. **Регистрация** — капча, требование ваучера, менеджер ваучеров,
   exit-логины.
6. **Tor** — режим (external/internal/off), адреса, мосты, статус, лог,
   перезапуск. Сохранение этого раздела само (пере)запускает Tor.
7. **Дизайн** — тема по умолчанию, показывать onionmail-reborn на странице About (Да/Нет, по умолчанию Да), большой/малый логотипы.
8. **ControlPort** — см. следующий раздел.

## 5. Порт Контроля и «шифрованный telnet»

Порт Контроля — telnet-интерфейс управления OnionMail на порту 9010.
Подключение: `om controlport connect` (встроенный клиент, `Ctrl+A` — помощь,
`Ctrl+]` — выход) или вручную: `telnet 127.0.0.1 9010` на хосте. Вход:
`server <NICK> <пароль>` (сервисный пароль, см. раздел 3); `su <RootPass>`
для root-команд (RootPass в `control.conf`).

**Шифрованный telnet** — это тот же Порт Контроля, завернутый в SSH-туннель:
у upstream-протокола нет собственного TLS.

- sshd слушает `127.0.0.1:9011` (только loopback), конфиг в
  `/etc/onionmail/ssh/sshd.conf`;
- туннель пробрасывает локальный порт на `127.0.0.1:9010`, шифрует трафик
  SSH: `ssh -p 9011 -N -L 9010:127.0.0.1:9010 om@127.0.0.1`, затем
  `telnet 127.0.0.1 9010`;
- встроенный клиент (`om controlport connect --encrypted` или «Подключиться
  по telnet шиф.» в `om setup`) поднимает туннель сам, внутренним ключом;
- авторизация: **password** — отдельный SSH-пароль (не совпадает с
  root-паролем; `om controlport ssh-pass --show` / `--set`) или **key** —
  добавьте публичный ключ в разделе 8 (алгоритмы: ed25519, RSA
  2048/3072/4096, ECDSA P-256/P-384/P-521). Встроенный клиент всегда ходит
  своим внутренним ключом.
- С текущей версии `om setup` → **Save** и все команды `om controlport …`
  сами запускают/перезапускают sshd — перезапуск контейнера для самого
  шифрованного порта не нужен (ключи/тип авторизации применяются сразу, а
  смена порта или пользователя потребует `om restart`).
- Требуется root: в Docker-контейнере недоступно (контейнер работает от
  непривилегированного пользователя); рассчитано на установку из `.deb`.

## 6. Статистика — где смотреть

- **`/admin/index.html`** — пользователи, размеры ящиков, диск, аптайм,
  версия.
- **`/admin/server.html`** — графики использования диска и HTTP-статусов
  (2xx / 403 / 4xx / 5xx) во времени. Фронт пишет замер каждые **15 минут**
  в `server-history.jsonl`; кнопка ↻ Refresh записывает текущие счетчики
  сразу. Диапазоны: 15 минут … все время; длинные диапазоны агрегируются
  в крупные корзины.
- **`om ap data stats`** — срез по диску и пользователям; **`om ap data
  server`** — последний 15-минутный замер (`--update` — принудительно новый);
  **`om ap data net`** — списки друзей и exit-ов. Добавьте `--last` для
  вывода одной строкой.
- **`stat` на Порту Контроля** (telnet) — счетчики Java-сервера:
  Messages-In, Messages-Out, UpTime и другие.
- Java-бэкенд также пишет свою статистику в CSV:
  `/var/log/onionmail/<NICK>-stats.csv` (`StatFile`) и бинарные счетчики в
  `<NICK>-stats.dat` (`BinStatFile`).

## 7. Ваучеры

`om voucher --gen --days N` (печатает код), `om voucher --rm КОД`,
`om voucher --ls`. Или `om setup` → `5. Регистрация` → `Voucher manager`
(G — создать, D — удалить, T — копировать, S — сохранить). «Require
vouchers» запрещает регистрацию без действующего кода.

### 7.1 Создание ящика из CLI

`om user new --name ИМЯ [--exit-name EXIT] [--passwd]` создаёт почтовый
ящик прямо из командной строки. Без `--passwd` оба пароля генерирует
сервер; с `--passwd` пароли POP3 и SMTP вводятся интерактивно (скрытый
ввод, подтверждение, до трёх попыток; сначала POP3, затем SMTP). Минимальная длина пароля — та, что требует бэкенд
(`PasswordSize`, см. `/etc/onionmail/filesystem.conf`; по умолчанию 24,
в комплекте поставки задано 39) и показывается в приглашении. Если stdin —
не терминал (пайп или закрытый stdin у `docker exec` без `-i`), вместо
скрытого ввода читаются две обычные строки: сначала POP3, затем SMTP; если
ввода нет вообще, команда печатает подсказку про `docker exec -it` вместо
голого «EOF». `--exit-name` задаёт exit-логин (то, что идёт до
`@<домен-exit-сервера>`): выбирается лучший exit-сервер (`bestexit`), при
отличии exit-имени от имени ящика создаётся алиас, и регистрируется
VMAT-адрес (`vmatreg exit@<домен>`) для клирнет-почты. Без `--exit-name`
ящик не сможет отправлять и получать клирнет-письма. Команда печатает все
данные: `username`, `exit-username`, `exit_name` (полный клирнет-адрес
`exit@<домен-exit-узла>`), `POP3pass`, `SMTPpass`, `email`
(`name@<server>.onion`), `email-VMAT` (`name@<домен-exit-узла>`) и — при
успешной VMAT-регистрации — `VMATpass`. Ящик сразу доступен для входа в
`/web` (веб-почта сохранит учётные данные после первого успешного входа).

`--exit-server СЕРВЕР` отменяет автоматический выбор: VMAT-адрес
регистрируется на указанном домене exit-сервера, а не на лучшем.

### 7.2 Удаление пользователя из CLI

`om user rm ИМЯ` сначала спрашивает `Y/N`. Продолжение — только при
ответе `y`/`Y` (или «yes»/«да»); любой другой ответ — включая EOF в
скриптах — ничего не удаляет. После подтверждения удаляются все данные
пользователя: серверный ящик (`deluser` уничтожает шифрованную базу
почты, её индекс, файл свойств и спам-лист), exit-алиас, созданный через
`--exit-name`, хранилище отправленных писем веб-почты
(`/var/lib/onionmail/webmail/sent/ИМЯ.json`) и запись в локальном
реестре.

### 7.3 Статистика по размеру ящиков

`om user stat ИМЯ` показывает, сколько места занимает почта
пользователя, отдельно входящие (POP3 STAT ящика по паролю из реестра
веб-почты) и исходящие (хранилище отправленных писем веб-почты). Без
имени выводится ТОП самых больших ящиков — по умолчанию 10 позиций.
`--max N` ограничивает ТОП N позициями (1..99999); `--max -1` снимает
ограничение.

## 8. Перезапуск, проверки, диагностика

- `om restart` — применяет сохраненные настройки: сервер OnionMail
  перезапускается (в Docker перезапускается весь контейнер).
- `om status` — текущее состояние и строка `sync:`, показывающая, совпадает
  ли `om.json` с живым конфигом.
- `om check` — проверяет конфигурацию и torrc.
- Логи: `/var/log/onionmail/` — `apply.log` (ошибки записи конфигов),
  `sshd-control.log` (шифрованный Порт Контроля), `tor.log`, `start.log`.
- Здоровье: `curl http://127.0.0.1:18000/healthz` и `/healthz/full`.
- Храните `sysop.txt`, `keyblock.txt` и `.service_pass` офлайн и в секрете.

----
<!-- lang: de -->
# OnionMail Reborn — Administratorhandbuch

`om guide` gibt diesen Text aus; `om guide ru`, `om guide de`, `om guide fr`,
`om guide es` geben ihn in anderen Sprachen aus.

## 1. Was darin steckt

- **OnionMail 1.12 (Java)** — das ursprüngliche, unveränderte Backend: SMTP
  (Port 20025), POP3 (20110), eingebauter HTTP (127.0.0.1:18001) und der
  ControlPort (Telnet-Protokoll, 127.0.0.2:9010).
- **om-front** — das Web-Front auf Port 18000 (als Onion-Port 80
  veröffentlicht): Webmail `/web`, Registrierung, Themes, Lokalisierung,
  die erweiterte Admin-Panel `/admin/…` und der Proxy für die
  eingebauten HTTP-Seiten.
- **om** — das Admin-CLI: `om setup`, `status`, `check`, `restart`, `ap`,
  `controlport`, `voucher`, `skip-tor`, `guide`.
- **Tor** — extern (Host-SOCKS), intern (Hidden Service im Container) oder
  aus (lokaler Modus ohne Onion).

## 2. Pfade und Ports (Kurzreferenz)

| Was | Wo |
|---|---|
| om-Zustand | `/etc/onionmail/om.json` |
| Server-Konfiguration | `/etc/onionmail/servers.d/1-<NICK>.conf` |
| Dienst- (Admin-)Passwort | `/etc/onionmail/.service_pass` |
| ControlPort-Konfiguration | `/etc/onionmail/control.conf` |
| Schlüssel/Konfig des verschlüsselten ControlPorts | `/etc/onionmail/ssh/` |
| Mailbox-Speicher | `/var/onionmail/<NICK>/` |
| Sysop-Zugänge (Erststart) | `/var/onionmail/<NICK>/sysop.txt` |
| Webmail-Registry (verschlüsselt) | `/var/lib/onionmail/webmail/registry.json` |
| Serverstatistik-Verlauf | `/var/lib/onionmail/webmail/server-history.jsonl` |
| Logs | `/var/log/onionmail/` |
| Ports | SMTP 20025, POP3 20110, Front 18000, HTTP-Backend 18001, ControlPort 9010, SSH 9011 |

## 3. Admin-Panel-Login und Passwörter

- Der **Login** des Serveradministrators ist der **NICK** (versteckter
  Servername). Änderbar in `om setup` → `1. Main` → `Hidden name (NICK)`,
  `2. Admin access` → `Admin login (NICK)` oder `8. ControlPort` → `Login
  (NICK)`. Nach **Save** werden Konfiguration, Mailverzeichnis und
  Hidden-Service-Verzeichnis sofort umbenannt; der Java-Server übernimmt den
  neuen Namen nach `om restart` (der Container startet neu).
- Das **Admin-Passwort** (`om ap passwd` oder `om setup` → `2. Admin access`
  → `Admin password`) ist das Dienst-Passwort. Es liegt in
  `/etc/onionmail/.service_pass` und als `PassWD` in der Serverkonfiguration
  und authentifiziert `server <NICK> <Passwort>` am ControlPort.
- Die Web-**Logon-Seite** (`/logon.html`) ist der Upstream-Sysop/Admin-Login:
  sie authentifiziert mit dem Postfach-Login und dem **POP3-Passwort** (nicht
  dem SMTP-Passwort). Die beim Erststart erzeugten Sysop-Zugänge stehen in
  `sysop.txt` — offline aufbewahren.
- Panel-Steuerung: `om ap enable|disable` aktiviert/deaktiviert den Login,
  `om ap hide|show [--enable]` versteckt/zeigt den Menüeintrag, `om ap data
  stats|server|net` zeigt die Zahlen im Terminal.

## 4. `om setup` — die Abschnitte

Werte werden beim Drücken von **Save** (oder `Ctrl+S`, bzw. „Save and exit“
bei `Ctrl+C`) in die Konfigurationsdateien geschrieben. Einstellungen, die
der Java-Server beim Start liest, greifen nach `om restart`; Front-Einstellungen
(Theme, Captcha, Panel) gelten innerhalb von Sekunden.

1. **Main** — Anzeigename, Onion-Adresse („Get from daemon“ fragt Tor ab),
   NICK, LANG, Relay-Modus.
2. **Admin access** — Login (NICK), Admin-Passwort, Panel ein/aus,
   Admin-Captcha.
3. **Limits** — Nachrichtenanzahl, Nachrichten- und Postfachgröße, Mailinglisten,
   Empfänger, Spamliste, Debug, gelesene Nachrichten löschen, EXIT/ENTER,
   Voucher-Logging.
4. **Server friends** — befreundete Onion-Server (in `feed.conf`).
5. **Registration** — Captcha, Voucher-Pflicht, Voucher-Manager,
   Exit-Logins.
6. **Tor** — Modus (external/internal/off), Adressen, Bridges, Status, Log,
   Neustart. Das Speichern dieses Abschnitts startet Tor automatisch neu.
7. **Design** — Standard-Theme, onionmail-reborn auf der About-Seite anzeigen (Ja/Nein, Standard Ja), großes/kleines Logo.
8. **ControlPort** — siehe nächster Abschnitt.

## 5. ControlPort und „verschlüsseltes Telnet“

Der ControlPort ist die Telnet-Verwaltungsoberfläche von OnionMail auf Port
9010. Verbindung: `om controlport connect` (eingebauter Client, `Ctrl+A` —
Hilfe, `Ctrl+]` — Beenden) oder manuell: `telnet 127.0.0.1 9010`. Login:
`server <NICK> <Passwort>` (Dienst-Passwort, siehe Abschnitt 3);
`su <RootPass>` für Root-Befehle (RootPass in `control.conf`).

**Verschlüsseltes Telnet** ist derselbe ControlPort in einem SSH-Tunnel —
das Upstream-Protokoll hat kein eigenes TLS:

- ein sshd lauscht auf `127.0.0.1:9011` (nur Loopback), Konfiguration in
  `/etc/onionmail/ssh/sshd.conf`;
- der Tunnel leitet einen lokalen Port an `127.0.0.1:9010` weiter, SSH
  verschlüsselt den Verkehr: `ssh -p 9011 -N -L 9010:127.0.0.1:9010
  om@127.0.0.1`, danach `telnet 127.0.0.1 9010`;
- der eingebaute Client (`om controlport connect --encrypted` oder
  „Connect via encrypted telnet“ im `om setup`) öffnet den Tunnel selbst
  mit seinem internen Schlüssel;
- Authentifizierung: **password** — eigenes SSH-Passwort, getrennt vom
  Root-Passwort (`om controlport ssh-pass --show` / `--set`), oder **key** —
  öffentlichen Schlüssel in Abschnitt 8 hinzufügen (Algorithmen: ed25519,
  RSA 2048/3072/4096, ECDSA P-256/P-384/P-521). Der eingebaute Client nutzt
  immer seinen internen Schlüssel.
- Seit der aktuellen Version starten `om setup` → **Save** und alle
  `om controlport …`-Befehle sshd automatisch neu — ein Container-Neustart
  ist für den verschlüsselten Port selbst nicht nötig (Schlüssel/Auth-Typ
  gelten sofort; Port oder Benutzer ändern erfordert `om restart`).
- Erfordert root: im Docker-Container nicht verfügbar (der Container läuft
  ohne Root); gedacht für `.deb`-Installationen.

## 6. Statistik — wo nachsehen

- **`/admin/index.html`** — Benutzer, Postfachgrößen, Festplatte, Uptime,
  Version.
- **`/admin/server.html`** — Diagramme für Festplattennutzung und
  HTTP-Statuscodes (2xx / 403 / 4xx / 5xx) über die Zeit. Das Front schreibt
  alle **15 Minuten** einen Messwert in `server-history.jsonl`; die Taste
  ↻ Refresh erfasst die aktuellen Zähler sofort. Bereiche: 15 Minuten …
  gesamter Zeitraum; lange Bereiche werden zu größeren Buckets zusammengefasst.
- **`om ap data stats`** — Festplatten-/Benutzer-Snapshot; **`om ap data
  server`** — letzter 15-Minuten-Messwert (`--update` erzwingt neuen);
  **`om ap data net`** — Freunde- und Exit-Listen. Mit `--last` einzeilig.
- **ControlPort `stat`** (Telnet) — Zähler des Java-Servers: Messages-In,
  Messages-Out, UpTime u. a.
- Das Java-Backend schreibt eigene CSV-Statistik nach
  `/var/log/onionmail/<NICK>-stats.csv` (`StatFile`) und binäre Zähler nach
  `<NICK>-stats.dat` (`BinStatFile`).

## 7. Voucher

`om voucher --gen --days N` (gibt einen Code aus), `om voucher --rm CODE`,
`om voucher --ls`. Oder `om setup` → `5. Registration` → `Voucher manager`
(G — erzeugen, D — löschen, T — kopieren, S — speichern). „Require vouchers“
ermöglicht die Registrierung nur mit gültigem Code.

### 7.1 Postfach über die CLI anlegen

`om user new --name NAME [--exit-name EXIT] [--passwd]` legt ein Postfach
direkt auf der Kommandozeile an. Ohne `--passwd` erzeugt der Server beide
Passwörter; mit `--passwd` werden das POP3- und das SMTP-Passwort
interaktiv eingegeben (verdeckte Eingabe, Bestätigung, drei Versuche,
zuerst POP3, dann SMTP). Die minimale Passwortlänge bestimmt der Server
(`PasswordSize`, siehe `/etc/onionmail/filesystem.conf`; Standard 24, die
mitgelieferte Konfiguration setzt 39) und wird im Prompt angezeigt. Ist stdin kein Terminal (Pipe oder das geschlossene
stdin von `docker exec` ohne `-i`), werden stattdessen zwei normale Zeilen
eingelesen, zuerst POP3, dann SMTP; fehlt die Eingabe ganz, gibt der Befehl
einen Hinweis zu `docker exec -it` aus, statt mit „EOF“ abzubrechen.
`--exit-name` setzt den Exit-Benutzernamen (der
Teil vor `@<Exit-Domain>`): der beste Exit-Server wird gewählt
(`bestexit`), bei abweichendem Exit-Namen wird ein Alias angelegt und eine
VMAT-Adresse (`vmatreg exit@<domain>`) für Clearnet-Post registriert. Ohne
`--exit-name` kann das Postfach keine Clearnet-Mails senden oder empfangen.
Der Befehl gibt alle Zugangsdaten aus: `username`, `exit-username`,
`POP3pass`, `SMTPpass`, `email` (`name@<server>.onion`), `email-VMAT`
(`name@<Exit-Domain>`) und — bei erfolgreicher VMAT-Registrierung —
`VMATpass`.

`--exit-server SERVER` überschreibt die automatische Wahl: die
VMAT-Adresse wird auf der angegebenen Exit-Server-Domain registriert,
nicht auf der besten.

### 7.2 Postfach über die CLI löschen

`om user rm NAME` fragt zuerst `Y/N`. Es geht nur mit `y`/`Y` (oder
"yes"/"да") weiter; jede andere Antwort — inklusive EOF in Skripten —
bricht ohne Änderungen ab. Nach der Bestätigung werden alle Daten des
Benutzers gelöscht: das serverseitige Postfach (`deluser` löscht die
verschlüsselte Mailbox-Datenbank, ihren Index, die Eigenschaftsdatei und
die Spam-Liste), den über `--exit-name` angelegten Exit-Alias, den
Sent-Speicher der Webmail (`/var/lib/onionmail/webmail/sent/NAME.json`)
und den Eintrag im lokalen Register.

### 7.3 Postfachgrößen-Statistik

`om user stat NAME` zeigt, wie viel Platz die Post des Benutzers belegt —
getrennt nach eingehend (POP3-STAT mit dem im Webmail-Register
gespeicherten Passwort) und ausgehend (Sent-Speicher der Webmail). Ohne
NAME wird ein TOP der größten Postfächer ausgegeben — standardmäßig 10
Positionen. `--max N` begrenzt den TOP auf N Positionen (1..99999);
`--max -1` hebt die Begrenzung auf.

## 8. Neustart, Prüfungen, Fehlersuche

- `om restart` — wendet gespeicherte Einstellungen an: der OnionMail-Server
  startet neu (in Docker startet der ganze Container neu).
- `om status` — aktueller Zustand und eine `sync:`-Zeile, ob `om.json` zur
  laufenden Konfiguration passt.
- `om check` — prüft Konfiguration und torrc.
- Logs: `/var/log/onionmail/` — `apply.log` (Konfig-Fehler),
  `sshd-control.log` (verschlüsselter ControlPort), `tor.log`, `start.log`.
- Gesundheit: `curl http://127.0.0.1:18000/healthz` und `/healthz/full`.
- `sysop.txt`, `keyblock.txt` und `.service_pass` offline und privat aufbewahren.

----
<!-- lang: fr -->
# OnionMail Reborn — guide de l'administrateur

`om guide` affiche ce texte ; `om guide ru`, `om guide de`, `om guide fr`,
`om guide es` l'affichent dans d'autres langues.

## 1. Ce qu'il y a à l'intérieur

- **OnionMail 1.12 (Java)** — le backend d'origine, non modifié : SMTP
  (port 20025), POP3 (20110), HTTP intégré (127.0.0.1:18001) et le
  ControlPort (protocole telnet, 127.0.0.2:9010).
- **om-front** — le front web sur le port 18000 (publié comme port 80 de
  l'onion) : webmail `/web`, inscription, thèmes, localisation, le panneau
  d'administration amélioré `/admin/…` et le proxy des pages HTTP intégrées.
- **om** — le CLI d'administration : `om setup`, `status`, `check`,
  `restart`, `ap`, `controlport`, `voucher`, `skip-tor`, `guide`.
- **Tor** — externe (SOCKS de l'hôte), interne (hidden service dans le
  conteneur) ou désactivé (mode local sans onion).

## 2. Chemins et ports (référence rapide)

| Quoi | Où |
|---|---|
| État om | `/etc/onionmail/om.json` |
| Configuration du serveur | `/etc/onionmail/servers.d/1-<NICK>.conf` |
| Mot de passe de service (admin) | `/etc/onionmail/.service_pass` |
| Configuration du ControlPort | `/etc/onionmail/control.conf` |
| Clés/config du ControlPort chiffré | `/etc/onionmail/ssh/` |
| Stockage des boîtes | `/var/onionmail/<NICK>/` |
| Identifiants sysop (premier démarrage) | `/var/onionmail/<NICK>/sysop.txt` |
| Registre webmail (chiffré) | `/var/lib/onionmail/webmail/registry.json` |
| Historique des statistiques | `/var/lib/onionmail/webmail/server-history.jsonl` |
| Journaux | `/var/log/onionmail/` |
| Ports | SMTP 20025, POP3 20110, front 18000, backend HTTP 18001, ControlPort 9010, SSH 9011 |

## 3. Connexion au panneau d'administration et mots de passe

- Le **login** de l'administrateur est le **NICK** (nom caché du serveur).
  À modifier dans `om setup` → `1. Main` → `Hidden name (NICK)`,
  `2. Admin access` → `Admin login (NICK)` ou `8. ControlPort` → `Login
  (NICK)`. Après **Save**, la configuration, le répertoire des mails et le
  répertoire du hidden service sont renommés immédiatement ; le serveur Java
  applique le nouveau nom après `om restart` (le conteneur redémarre).
- Le **mot de passe admin** (`om ap passwd` ou `om setup` → `2. Admin access`
  → `Admin password`) est le mot de passe de service. Il est stocké dans
  `/etc/onionmail/.service_pass` et comme `PassWD` dans la configuration, et
  authentifie `server <NICK> <mot de passe>` sur le ControlPort.
- La page web **Logon** (`/logon.html`) est la connexion sysop/admin de
  upstream : elle authentifie avec le login de la boîte et le **mot de passe
  POP3** (pas SMTP). Les identifiants sysop créés au premier démarrage sont
  dans `sysop.txt` — à garder hors ligne.
- Contrôle du panneau : `om ap enable|disable` active/désactive la connexion,
  `om ap hide|show [--enable]` masque/affiche l'entrée de menu, `om ap data
  stats|server|net` affiche les chiffres dans le terminal.

## 4. `om setup` — les sections

Les valeurs sont écrites dans les fichiers de configuration quand vous
appuyez sur **Save** (ou `Ctrl+S`, ou « Save and exit » via `Ctrl+C`). Les
réglages lus par le serveur Java au démarrage s'appliquent après
`om restart` ; ceux du front seul (thème, captcha, panneau) s'appliquent
en quelques secondes.

1. **Main** — nom affiché, adresse onion (« Get from daemon » la lit auprès
   de Tor), NICK, LANG, mode relay.
2. **Admin access** — login (NICK), mot de passe admin, activation du
   panneau, captcha admin.
3. **Limits** — nombre de messages, taille des messages et des boîtes,
   listes de diffusion, destinataires, liste de spam, debug, suppression des
   messages lus, EXIT/ENTER, journal des vouchers.
4. **Server friends** — serveurs onion amis (écrits dans `feed.conf`).
5. **Registration** — captcha, exigence de voucher, gestionnaire de
   vouchers, exit-logins.
6. **Tor** — mode (external/internal/off), adresses, bridges, état, journal,
   redémarrage. L'enregistrement de cette section (re)démarre Tor
   automatiquement.
7. **Design** — thème par défaut, afficher onionmail-reborn sur la page À propos (Oui/Non, Oui par défaut), logos grand/petit.
8. **ControlPort** — voir la section suivante.

## 5. ControlPort et « telnet chiffré »

Le ControlPort est l'interface d'administration telnet d'OnionMail sur le
port 9010. Connexion : `om controlport connect` (client intégré, `Ctrl+A` —
aide, `Ctrl+]` — sortie) ou manuellement : `telnet 127.0.0.1 9010`.
Connexion : `server <NICK> <mot de passe>` (mot de passe de service, voir
section 3) ; `su <RootPass>` pour les commandes root (RootPass dans
`control.conf`).

Le **telnet chiffré** est le même ControlPort enveloppé dans un tunnel SSH —
le protocole upstream n'a pas de TLS propre :

- un sshd écoute sur `127.0.0.1:9011` (loopback uniquement), configuration
  dans `/etc/onionmail/ssh/sshd.conf` ;
- le tunnel transfère un port local vers `127.0.0.1:9010` et SSH chiff le
  trafic : `ssh -p 9011 -N -L 9010:127.0.0.1:9010 om@127.0.0.1`, puis
  `telnet 127.0.0.1 9010` ;
- le client intégré (`om controlport connect --encrypted` ou « Connect via
  encrypted telnet » dans `om setup`) ouvre lui-même le tunnel avec sa clé
  interne ;
- authentification : **password** — un mot de passe SSH dédié, distinct du
  mot de passe root (`om controlport ssh-pass --show` / `--set`), ou
  **key** — ajoutez votre clé publique dans la section 8 (algorithmes :
  ed25519, RSA 2048/3072/4096, ECDSA P-256/P-384/P-521). Le client intégré
  utilise toujours sa clé interne.
- Depuis la version actuelle, **Save** dans `om setup` et toutes les
  commandes `om controlport …` (re)démarrent sshd automatiquement — pas
  besoin de redémarrer le conteneur pour le port chiffré lui-même (clés/type
  d'authentification s'appliquent aussitôt ; changer le port ou l'utilisateur
  requiert `om restart`).
- Nécessite root : indisponible dans le conteneur Docker (il tourne sans
  root) ; prévu pour les installations `.deb`.

## 6. Statistiques — où regarder

- **`/admin/index.html`** — utilisateurs, tailles des boîtes, disque, uptime,
  version.
- **`/admin/server.html`** — graphiques d'utilisation disque et de statuts
  HTTP (2xx / 403 / 4xx / 5xx) dans le temps. Le front écrit un échantillon
  toutes les **15 minutes** dans `server-history.jsonl` ; le bouton ↻
  Refresh enregistre immédiatement les compteurs actuels. Plages :
  15 minutes … tout ; les longues plages sont agrégées en seaux plus grands.
- **`om ap data stats`** — instantané disque/utilisateurs ; **`om ap data
  server`** — dernier échantillon 15 minutes (`--update` force un nouveau) ;
  **`om ap data net`** — listes d'amis et de sorties. Ajoutez `--last` pour
  une sortie en une ligne.
- **`stat` sur le ControlPort** (telnet) — compteurs du serveur Java :
  Messages-In, Messages-Out, UpTime, etc.
- Le backend Java écrit aussi ses statistiques CSV dans
  `/var/log/onionmail/<NICK>-stats.csv` (`StatFile`) et ses compteurs
  binaires dans `<NICK>-stats.dat` (`BinStatFile`).

## 7. Vouchers

`om voucher --gen --days N` (affiche un code), `om voucher --rm CODE`,
`om voucher --ls`. Ou `om setup` → `5. Registration` → `Voucher manager`
(G — générer, D — supprimer, T — copier, S — enregistrer). « Require
vouchers » rend l'inscription impossible sans code valide.

### 7.1 Créer une boîte depuis la CLI

`om user new --name NOM [--exit-name EXIT] [--passwd]` crée une boîte aux
lettres directement en ligne de commande. Sans `--passwd`, le serveur
génère les deux mots de passe ; avec `--passwd`, les mots de passe POP3 et
SMTP sont saisis interactivement (saisie masquée, confirmation, trois
essais, POP3 d'abord, puis SMTP). La longueur minimale du mot de passe est
celle imposée par le serveur (`PasswordSize`, voir
`/etc/onionmail/filesystem.conf` ; 24 par défaut, la configuration livrée
fixe 39) et est affichée dans l'invite. Si stdin n'est pas un terminal (un tube,
ou le stdin fermé de `docker exec` sans `-i`), deux lignes ordinaires sont
lues à la place, POP3 d'abord, puis SMTP ; sans aucune entrée, la commande
affiche une indication sur `docker exec -it` au lieu d'échouer avec « EOF ».
`--exit-name` définit l'identifiant exit
(la partie avant `@<domaine-exit>`) : le meilleur serveur exit est choisi
(`bestexit`), un alias est créé si l'identifiant exit diffère du nom de la
boîte, et une adresse VMAT (`vmatreg exit@<domaine>`) est enregistrée pour
le courrier clearnet. Sans `--exit-name`, la boîte ne peut pas envoyer ni
recevoir de courrier clearnet. La commande affiche toutes les
informations : `username`, `exit-username`, `exit_name` (l'adresse
clearnet complète `exit@<domaine-exit>`), `POP3pass`, `SMTPpass`,
`email` (`name@<server>.onion`), `email-VMAT` (`name@<domaine-exit>`) et,
en cas de succès de l'enregistrement VMAT, `VMATpass`.

`--exit-server SERVEUR` remplace le choix automatique : l'adresse VMAT est
enregistrée sur le domaine exit indiqué, et non sur le meilleur.

### 7.2 Supprimer un utilisateur depuis la CLI

`om user rm NOM` demande d'abord `Y/N`. Seul `y`/`Y` (ou "yes"/"да")
continue ; toute autre réponse — y compris EOF dans un script — n'efface
rien. Après confirmation, toutes les données de l'utilisateur sont
supprimées : la boîte côté serveur (`deluser` efface la base chiffrée,
son index, le fichier de propriétés et la liste spam), l'alias exit créé
via `--exit-name`, le stockage des messages envoyés de la webmail
(`/var/lib/onionmail/webmail/sent/NOM.json`) et l'entrée du registre
local.

### 7.3 Statistique de taille des boîtes

`om user stat NOM` affiche la place occupée par le courrier de
l'utilisateur, séparé en entrant (POP3 STAT avec le mot de passe gardé
dans le registre webmail) et sortant (stockage des messages envoyés).
Sans NOM, la commande affiche un TOP des plus grosses boîtes — 10
positions par défaut. `--max N` limite le TOP à N positions (1..99999) ;
`--max -1` supprime la limite.

## 8. Redémarrage, vérifications, diagnostic

- `om restart` — applique les réglages enregistrés : le serveur OnionMail
  redémarre (sous Docker, tout le conteneur redémarre).
- `om status` — état courant et ligne `sync:` indiquant si `om.json`
  correspond à la configuration vivante.
- `om check` — valide la configuration et le torrc.
- Journaux : `/var/log/onionmail/` — `apply.log` (erreurs d'écriture),
  `sshd-control.log` (ControlPort chiffré), `tor.log`, `start.log`.
- Santé : `curl http://127.0.0.1:18000/healthz` et `/healthz/full`.
- Gardez `sysop.txt`, `keyblock.txt` et `.service_pass` hors ligne et secrets.

----
<!-- lang: es -->
# OnionMail Reborn — guía del administrador

`om guide` muestra este texto; `om guide ru`, `om guide de`, `om guide fr`,
`om guide es` lo muestran en otros idiomas.

## 1. Qué hay dentro

- **OnionMail 1.12 (Java)** — el backend original, sin modificar: SMTP
  (puerto 20025), POP3 (20110), HTTP integrado (127.0.0.1:18001) y el
  ControlPort (protocolo telnet, 127.0.0.2:9010).
- **om-front** — el frontal web en el puerto 18000 (publicado como puerto
  80 de la onion): webmail `/web`, registro, temas, localización, el panel
  de administración mejorado `/admin/…` y el proxy de las páginas HTTP
  integradas.
- **om** — la CLI de administración: `om setup`, `status`, `check`,
  `restart`, `ap`, `controlport`, `voucher`, `skip-tor`, `guide`.
- **Tor** — externo (SOCKS del host), interno (hidden service en el
  contenedor) o desactivado (modo local sin onion).

## 2. Rutas y puertos (referencia rápida)

| Qué | Dónde |
|---|---|
| Estado de om | `/etc/onionmail/om.json` |
| Configuración del servidor | `/etc/onionmail/servers.d/1-<NICK>.conf` |
| Contraseña de servicio (admin) | `/etc/onionmail/.service_pass` |
| Configuración del ControlPort | `/etc/onionmail/control.conf` |
| Claves/config del ControlPort cifrado | `/etc/onionmail/ssh/` |
| Almacenamiento de buzones | `/var/onionmail/<NICK>/` |
| Credenciales sysop (primer arranque) | `/var/onionmail/<NICK>/sysop.txt` |
| Registro de webmail (cifrado) | `/var/lib/onionmail/webmail/registry.json` |
| Historial de estadísticas | `/var/lib/onionmail/webmail/server-history.jsonl` |
| Registros | `/var/log/onionmail/` |
| Puertos | SMTP 20025, POP3 20110, front 18000, backend HTTP 18001, ControlPort 9010, SSH 9011 |

## 3. Inicio de sesión del panel y contraseñas

- El **login** del administrador del servidor es el **NICK** (nombre oculto
  del servidor). Se cambia en `om setup` → `1. Main` → `Hidden name (NICK)`,
  `2. Admin access` → `Admin login (NICK)` o `8. ControlPort` → `Login
  (NICK)`. Tras **Save**, la configuración, el directorio de correo y el
  directorio del hidden service se renombran de inmediato; el servidor Java
  aplica el nuevo nombre tras `om restart` (el contenedor se reinicia).
- La **contraseña admin** (`om ap passwd` o `om setup` → `2. Admin access` →
  `Admin password`) es la contraseña de servicio. Se guarda en
  `/etc/onionmail/.service_pass` y como `PassWD` en la configuración, y
  autentica `server <NICK> <contraseña>` en el ControlPort.
- La página web **Logon** (`/logon.html`) es el acceso sysop/admin de
  upstream: autentica con el login del buzón y la **contraseña POP3** (no la
  SMTP). Las credenciales sysop creadas en el primer arranque están en
  `sysop.txt` — guárdalas fuera de línea.
- Control del panel: `om ap enable|disable` activa/desactiva el acceso,
  `om ap hide|show [--enable]` oculta/muestra la entrada del menú, `om ap
  data stats|server|net` muestra las cifras en la terminal.

## 4. `om setup` — qué hace cada sección

Los valores se escriben en los archivos de configuración al pulsar **Save**
(o `Ctrl+S`, o «Save and exit» con `Ctrl+C`). Los ajustes que el servidor
Java lee al arrancar se aplican tras `om restart`; los que solo afectan al
front (tema, captcha, panel) se aplican en segundos.

1. **Main** — nombre visible, dirección onion («Get from daemon» la lee de
   Tor), NICK, LANG, modo relay.
2. **Admin access** — login (NICK), contraseña admin, activar el panel,
   captcha del admin.
3. **Limits** — número de mensajes, tamaño de mensajes y buzón, listas,
   destinatarios, lista de spam, debug, borrar mensajes leídos, EXIT/ENTER,
   registro de vouchers.
4. **Server friends** — servidores onion amigos (se escriben en
   `feed.conf`).
5. **Registration** — captcha, exigencia de voucher, gestor de vouchers,
   exit-logins.
6. **Tor** — modo (external/internal/off), direcciones, bridges, estado,
   registro, reinicio. Al guardar esta sección se (re)inicia Tor
   automáticamente.
7. **Design** — tema por defecto, mostrar onionmail-reborn en la página About (Sí/No, por defecto Sí), logotipos grande/pequeño.
8. **ControlPort** — ver la sección siguiente.

## 5. ControlPort y «telnet cifrado»

El ControlPort es la interfaz de administración telnet de OnionMail en el
puerto 9010. Conexión: `om controlport connect` (cliente integrado,
`Ctrl+A` — ayuda, `Ctrl+]` — salir) o manualmente: `telnet 127.0.0.1 9010`.
Acceso: `server <NICK> <contraseña>` (contraseña de servicio, sección 3);
`su <RootPass>` para comandos root (RootPass en `control.conf`).

El **telnet cifrado** es el mismo ControlPort envuelto en un túnel SSH: el
protocolo upstream no tiene TLS propio.

- un sshd escucha en `127.0.0.1:9011` (solo loopback), configuración en
  `/etc/onionmail/ssh/sshd.conf`;
- el túnel reenvía un puerto local a `127.0.0.1:9010` y SSH cifra el
  tráfico: `ssh -p 9011 -N -L 9010:127.0.0.1:9010 om@127.0.0.1`, luego
  `telnet 127.0.0.1 9010`;
- el cliente integrado (`om controlport connect --encrypted` o «Connect via
  encrypted telnet» en `om setup`) abre el túnel por sí mismo con su clave
  interna;
- autenticación: **password** — una contraseña SSH dedicada, distinta de la
  contraseña root (`om controlport ssh-pass --show` / `--set`), o **key** —
  añade tu clave pública en la sección 8 (algoritmos: ed25519, RSA
  2048/3072/4096, ECDSA P-256/P-384/P-521). El cliente integrado siempre usa
  su clave interna.
- Desde la versión actual, **Save** en `om setup` y todos los comandos
  `om controlport …` (re)inician sshd automáticamente — no hace falta
  reiniciar el contenedor para el puerto cifrado en sí (claves/tipo de
  autenticación se aplican al momento; cambiar el puerto o el usuario
  requiere `om restart`).
- Requiere root: no disponible en el contenedor Docker (funciona sin root);
  pensado para instalaciones `.deb`.

## 6. Estadísticas — dónde mirar

- **`/admin/index.html`** — usuarios, tamaños de buzones, disco, uptime,
  versión.
- **`/admin/server.html`** — gráficos de uso de disco y estados HTTP
  (2xx / 403 / 4xx / 5xx) en el tiempo. El front escribe una muestra cada
  **15 minutos** en `server-history.jsonl`; el botón ↻ Refresh registra los
  contadores actuales al instante. Rangos: 15 minutos … todo; los rangos
  largos se agregan en cubos mayores.
- **`om ap data stats`** — instantánea de disco y usuarios; **`om ap data
  server`** — última muestra de 15 minutos (`--update` fuerza una nueva);
  **`om ap data net`** — listas de amigos y exits. Añade `--last` para una
  sola línea.
- **`stat` en el ControlPort** (telnet) — contadores del servidor Java:
  Messages-In, Messages-Out, UpTime y otros.
- El backend Java también escribe su estadística CSV en
  `/var/log/onionmail/<NICK>-stats.csv` (`StatFile`) y contadores binarios
  en `<NICK>-stats.dat` (`BinStatFile`).

## 7. Vouchers

`om voucher --gen --days N` (muestra un código), `om voucher --rm CÓDIGO`,
`om voucher --ls`. O `om setup` → `5. Registration` → `Voucher manager`
(G — generar, D — borrar, T — copiar, S — guardar). «Require vouchers»
impide el registro sin un código válido.

### 7.1 Crear un buzón desde la CLI

`om user new --name NOMBRE [--exit-name EXIT] [--passwd]` crea un buzón
directamente desde la línea de órdenes. Sin `--passwd`, el servidor genera
ambas contraseñas; con `--passwd`, las contraseñas POP3 y SMTP se
introducen de forma interactiva (entrada oculta, confirmación, tres
intentos, primero POP3 y luego SMTP). La longitud mínima de la contraseña
es la que impone el servidor (`PasswordSize`, véase
`/etc/onionmail/filesystem.conf`; 24 por defecto, la configuración incluida
fija 39) y se muestra en el indicador. Si stdin no es un terminal (una tubería
o el stdin cerrado de `docker exec` sin `-i`), se leen dos líneas normales en
su lugar, primero POP3 y luego SMTP; si no llega ninguna entrada, la orden
muestra una pista sobre `docker exec -it` en vez de fallar con «EOF».
`--exit-name` define el usuario de
exit (la parte anterior a `@<dominio-exit>`): se elige el mejor servidor
exit (`bestexit`), se crea un alias si el usuario de exit difiere del
nombre del buzón y se registra una dirección VMAT
(`vmatreg exit@<dominio>`) para el correo clearnet. Sin `--exit-name`, el
buzón no podrá enviar ni recibir correo clearnet. La orden muestra todos
los datos: `username`, `exit-username`, `exit_name` (la dirección
clearnet completa `exit@<dominio-exit>`), `POP3pass`, `SMTPpass`, `email`
(`name@<server>.onion`), `email-VMAT` (`name@<dominio-exit>`) y, si el
registro VMAT tuvo éxito, `VMATpass`.

`--exit-server SERVIDOR` anula la elección automática: la dirección VMAT
se registra en el dominio exit indicado, no en el mejor.

### 7.2 Borrar un usuario desde la CLI

`om user rm NOMBRE` pregunta primero `Y/N`. Solo `y`/`Y` (o
"yes"/«да») continúa; cualquier otra respuesta — incluido EOF en
scripts — no borra nada. Tras confirmar se eliminan todos los datos del
usuario: el buzón del servidor (`deluser` destruye la base cifrada, su
índice, el archivo de propiedades y la lista spam), el alias exit creado
con `--exit-name`, el almacén de enviados de la webmail
(`/var/lib/onionmail/webmail/sent/NOMBRE.json`) y la entrada del
registro local.

### 7.3 Estadística de tamaño de buzones

`om user stat NOMBRE` muestra cuánto ocupa el correo del usuario,
separado en entrante (POP3 STAT con la contraseña guardada en el
registro webmail) y saliente (almacén de enviados). Sin NOMBRE se imprime
un TOP de los buzones más grandes — 10 posiciones por defecto. `--max N`
limita el TOP a N posiciones (1..99999); `--max -1` quita el límite.

## 8. Reinicio, comprobaciones, diagnóstico

- `om restart` — aplica los ajustes guardados: el servidor OnionMail se
  reinicia (en Docker se reinicia todo el contenedor).
- `om status` — estado actual y la línea `sync:` que indica si `om.json`
  coincide con la configuración en vivo.
- `om check` — valida la configuración y el torrc.
- Registros: `/var/log/onionmail/` — `apply.log` (errores de escritura),
  `sshd-control.log` (ControlPort cifrado), `tor.log`, `start.log`.
- Salud: `curl http://127.0.0.1:18000/healthz` y `/healthz/full`.
- Guarda `sysop.txt`, `keyblock.txt` y `.service_pass` fuera de línea y en
  secreto.
