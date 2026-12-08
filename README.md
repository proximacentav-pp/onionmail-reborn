# OnionMail Reborn

Docker-сборка OnionMail 1.12 с улучшенными веб-интерфейсом, админ-панелью,
многоязычным интерфейсом. Версия CLI: beta 0.6-4 (см. [CHANGELOG.md](CHANGELOG.md)).
С лицензией GPL-3.0 (см. `LICENSE` и `NOTICE`).

## Возможности

- OnionMail SMTP/POP3, встроенный HTTP и Tor daemon.
- Веб-почта `/web`: вход по основному логину + паролям SMTP и POP3.
- поддержка exit-логинов.
- Улучшенная админ-панель `/admin/index.html`: статистика, диаграммы, размеры ящиков,
  реестр пользователей, управление ваучерами и ручное добавление/проверка ящиков.
  Остальные настройки сервера редактируются только через `om setup`, не из панели.
- Языки интерфейса: English (стандартный), Deutsch, Français, Русский, Español.
  Переключатель `Language` находится в верхнем углу; выбор хранится в cookie.
- Светлая и тёмная темы для встроенных страниц OnionMail, веб-почты и админ-панели.
  Тема по умолчанию задаётся в `om setup` → `7. Design`, а переключатель
  «солнце/луна» рядом с языком сохраняет выбор в браузере.
- Свой логотип: в `7. Design` выберите `Add logo` и укажите путь к PNG/JPG
  внутри контейнера. `Reset logo` возвращает стандартный логотип OnionMail.
  Файл с хоста можно заранее скопировать:
  `docker cp logo.png onionmail:/tmp/logo.png`.
- ПортКонтроля (`om setup` → `8. ControlPort`): включение/выключение,
  пароль root (S — показать/скрыть), логин (тот же ONIONMAIL_NICK)
  и встроенный telnet-клиент (`Ctrl+A` — помощь, `Ctrl+]` — выход).
- Шифрованный ПортКонтроля (SSH-тунель) ; SSH слушает только `127.0.0.1`. Кнопка
  `Подключиться по telnet шиф.` поднимает SSH-туннель, кнопка
  `Подключиться по telnet нешиф.` открывает обычный telnet
  Пароль SSH отдельный от root-пароля ПортКонтроля (генерируется
  автоматически); посмотреть/задать его: `om controlport ssh-pass --show`
  и `om controlport ssh-pass --set <пароль>`. С текущей версии `om setup`
  (Save) и команды `om controlport ...` сами запускают/перезапускают sshd,
  поэтому отдельный перезапуск контейнера для включения шифрованного порта
  не нужен (изменение порта/пользователя применяется после `om restart`;
  перед `om restart` сохраните все изменения).
  В разделе также есть `Тип авторизации` (`Password`/`Key`), алгоритм
  ключа, текущий ключ (отпечаток) и добавление/удаление публичного ключа.
  В режиме `Key` пароль отключён, внешние клиенты входят по добавленному
  ключу; в режиме `Password` этот ключ исключается из `authorized_keys`,
  но остаётся сохраненным для обратного переключения. Встроенный клиент
  всегда использует внутренний ключ. Ключи применяются без перезапуска,
  смена типа авторизации/порта/пользователя — после рестарта. Поддерживаются
  ed25519, RSA2048/3072/4096 и ECDSA P-256/P-384/P-521
  (ECDSA-secp256k1, P-192 и Curve224 не поддерживаются). Ручное подключение:
  `ssh -p 9011 -N -L 19010:127.0.0.1:9010 om@127.0.0.1`, затем
  `telnet 127.0.0.1 19010`. Из CLI: `om controlport connect` (обычный
  telnet-клиент).

  > **Важно:** в Docker-контейнере SSH-ПортКонтроль недоступен — контейнер
  > работает от непривилегированного пользователя. Функция рассчитана на
  > установку через `.deb`-пакет на хосте.
- Создание почтовых ящиков из CLI: `om user new --name ИМЯ
  [--exit-name EXIT] [--exit-server СЕРВЕР] [--passwd]` — заводит ящик
  через ПортКонтроля (`addusr`) и печатает все данные пользователя:
  username, exit-username, POP3pass, SMTPpass, email
  (`name@<server>.onion`), email-VMAT (`exit@<домен-exit-сервера>`) и
  VMATpass. Без `--exit-name` клирнет-доступ не настраивается; с ним
  регистрируется VMAT-адрес — на лучшем exit-сервере либо, при
  `--exit-server`, на указанном. С `--passwd` пароли POP3 и SMTP вводятся
  интерактивно в стиле утилиты `passwd` (скрытый ввод, подтверждение),
  без него их генерирует сервер.
- Удаление пользователя из CLI: `om user rm ИМЯ` — подтверждение `Y/N`
  (продолжение только при `y`/`Y`), затем удаляются все данные
  пользователя: серверный ящик (`deluser`), exit-алиас, отправленные
  письма веб-почты и запись в локальном реестре.
- Статистика ящиков из CLI: `om user stat [ИМЯ] [--max N]` — сколько
  места занимает почта пользователя по входящим/исходящим письмам; без
  имени — ТОП самых больших ящиков (по умолчанию 10 позиций), `--max N`
  ограничивает ТОП (1..99999, `-1` — без ограничения).
- Ограничение пользователя из CLI: `om user ban <user@domain.onion>`
  (или голый логин до `@`) блокирует выбранные каналы (`--scope`:
  `pop3`, `smtp`, `web-mail`, `web-mail-in`, `web-mail-out`, `all` —
  по умолчанию все), отзывает сессии в них и отправляет пользователю
  машинно-читаемое уведомление (`ban_id` — ключ корреляции). Вход в
  веб-почту не блокируется никогда: заблокированный пользователь
  сохраняет доступ на чтение. Опции: `--reason`, `--duration`
  (`30m`, `2d`, `1y`, `forever`), `--dry-run`, `--yes`, `--json`,
  `--force`. Повторный вызов без `--force` возвращает `already banned`;
  всё пишется в append-only журнал аудита. Обратное действие —
  `om user unban`.
- Бэкапы (`om setup` → `9. Backups`): полный снимок сервера (конфигурация
  `/etc/onionmail`, почта `/var/onionmail`, wwwroot и логотипы, torrc и
  состояние Tor; без логов и без самого каталога бэкапов) в tar.gz под
  `/var/lib/onionmail/backups` — этот путь персистентен и в Docker, и в
  .deb-установке. `Create backup (+)` создаёт бэкап и спрашивает имя
  (разрешены символы a-z A-Z 0-9 и `:.,<>{}[]()&?^%$@#!~\``),
  `Add backup from path` вносит уже существующий архив по пути в список.
  Для выбранного бэкапа: `Пробел` — удалить (после подтверждения),
  `Enter` — откат (после подтверждения; сервер останавливается, архив
  распаковывается поверх текущих данных, затем предлагается `om restart`).
  Файлы, созданные после бэкапа, при откате не удаляются — архив
  распаковывается поверх.
- для просмотра команд: `om` или `om help`
- руководство администратора: `guide.md` (en/ru/de/fr/es, разделённые
  `\n----\n`) или прямо из CLI: `om guide` (английский), `om guide ru`,
  `om guide de`, `om guide fr`, `om guide es` — гайд встроен в бинарник
- `om restart` — применить сохраненные настройки (перезапуск OnionMail,
  в Docker — контейнера)
- оригинальные команды из OnionMail сохранены

## Сборка .deb для Debian

Кроме Docker-образа из исходников можно собрать обычный Debian-пакет. Команда
собирает `om`, `om-front`, `om-voucher`, добавляет ресурсы и упаковывает их
вместе с оригинальным OnionMail 1.12 из `onionmail_1.12.0-1_all.deb`:

```bash
make deb
# или: ./scripts/build-deb.sh
```

Готовый пакет и контрольная сумма появляются в корне репозитория:

```text
onionmail-reborn_<версия>_amd64.deb
onionmail-reborn_<версия>_amd64.deb.sha256
```

Для публикации выпусков используйте GitHub Releases: готовые `.deb` и
скриншоты не следует коммитить в git напрямую — они раздувают историю.

Версию можно переопределить: `REBORN_VERSION=0.7 make deb`,
`DEB_VERSION=1.12.0+reborn0.7-1 make deb`.

Установка на Debian:

```bash
sudo apt install ./onionmail-reborn_1.12.0+reborn0.6-1_amd64.deb
sudo om setup
sudo systemctl status onionmail onionmail-front
```

`make` без цели равнозначен `make deb`; `make bin` собирает только бинарники
в `build/bin`, `make test` запускает тесты, `make clean` очищает артефакты.

## Быстрый старт

```bash
docker run -d --pull always \
  -p 127.0.0.1:18000:18000 \
  -e WEB_BIND=0.0.0.0 \
  -e TOR_MODE=off \
  proximityext4/onionmail-reborn:latest
    # потом внутри контейнера выполнить om setup для первичной настройки
```
или:

```bash
cp .env.example .env
# укажите параметры в .env под ваш сервер (все это можно указать по docker exec (название контейнера) om setup)
docker compose build
docker compose up -d
```

Проверка:

```bash
docker compose ps
curl -fsS http://127.0.0.1:18000/healthz          # короткая проверка front
curl -fsS http://127.0.0.1:18000/healthz/full    # JSON: ядро, onion, uptime
```

Для публикации hidden service на хосте (рекомендуется) запустите:

```bash
sudo ./host_tor_setup.sh
```

и укажите полученный `.onion` в `ONION_ADDRESS` в `.env`.

### Root-доступ внутри контейнера

Контейнер по умолчанию работает от непривилегированного пользователя
`debian-onionmail`, а административные команды (`om setup`, `om controlport ...`
и т.д.) требуют uid 0. Пароль root в контейнере заблокирован (стандартное
состояние образа Debian), поэтому `su` не работает — вместо него используйте
passwordless `sudo`, встроенный в образ:

```bash
# войти в контейнер и выполнить настройку
docker exec -it onionmail bash
sudo om setup

# или сразу от root, без входа в оболочку
docker exec -it -u root onionmail om setup
```

(замените `onionmail` на имя вашего контейнера или сервиса compose).

Если хотите, чтобы контейнер в принципе работал от root (когда все процессы,
включая ядро OnionMail и tor, выполняются с uid 0), запустите его с флагом
`--user root` — `entrypoint.sh` поддерживает оба режима:

```bash
docker run -d --user root ... proximityext4/onionmail-reborn:latest
```

По умолчанию это делать не нужно: работа под непривилегированным пользователем
уменьшает поверхность атаки, а sudo закрывает потребность в root для
редактирования конфигурации.

### Локальный доступ без Tor (bridge-сеть)

По умолчанию контейнер использует `network_mode: host` и front слушает
`127.0.0.1:18000`. Если контейнер запущен в обычной bridge-сети, порт нужно
опубликовать, а front — перевести на `0.0.0.0`:

```bash
docker run -d --name om-test \
  -p 127.0.0.1:18000:18000 \
  -e WEB_BIND=0.0.0.0 -e TOR_MODE=off \
  -v om-test-etc:/etc/onionmail \
  -v om-test-lib:/var/lib/onionmail \
  -v om-test-mail:/var/onionmail \
  -v om-test-log:/var/log/onionmail \
  -v om-test-tor:/var/lib/tor \
  proximityext4/onionmail-reborn:latest
```

Или используйте готовый override:

```bash
docker compose -f docker-compose.yml -f docker-compose.bridge.yml up -d
```

После этого сайт доступен на `http://127.0.0.1:18000/`.
В bridge-режиме без доступа к Tor контейнер работает локально, без onion.
Если `ONION_ADDRESS` не задан, при первом запуске создаётся локальный
placeholder-адрес; наружу он не публикуется.

## Переменные из .env

| Переменная | Назначение |
|---|---|
| `ONIONMAIL_NICK` | Внутреннее имя сервера (по умолчанию `onionmail`) |
| `ONIONMAIL_DISPLAY_NAME` | Отображаемое имя сервера |
| `ONION_ADDRESS` | Адрес.onion (обязателен при USE_HOST_TOR=1) |
| `USE_HOST_TOR` | 1 — использовать Tor хоста, 0 — Tor внутри контейнера (по умолчанию 0) |
| `TOR_MODE` | `external` / `internal` / `off`; если не задан, выводится из `USE_HOST_TOR`. `off` — локальный режим без onion |
| `TOR_IP`, `TOR_PORT` | SOCKS-прокси Tor |
| `WEB_BIND` | Адрес, который слушает front (по умолчанию `127.0.0.1`) |
| `WEB_PORT` | Порт front (по умолчанию `18000`) |
| `DEFAULT_THEME` | Тема по умолчанию: `light` или `dark` |
| `SYSOP_SMTP_PASSWORD`, `SYSOP_POP3_PASSWORD` | Необязательные пароли sysop при первичной генерации |
| `CAPTCHA_DISABLE` | yes не рекомендуется; обычно CAPTCHA включена |

Секреты и пароли не коммитятся: `.env`, `sysop.txt`, `keyblock.txt` и
`registry.json` остаются в Docker-томах/локально.

## Языки

Все пользовательские страницы проекта (`/web`, `/register.html`-надстройки,
`/admin/index.html`) переведены на 5 языков. Встроенные страницы OnionMail
дополнительно переводятся, выбор языка справа сверху
сохраняется для всего сайта.

- English — стандартный
- Deutsch
- Français
- Русский
- Español

## Структура

```
Dockerfile                    сборка образа и бинарных файлов go
Makefile                      цели bin/deb/test/clean
scripts/build-deb.sh          сборка Debian-пакета onionmail-reborn
packaging/                    systemd-юнит и настройки front для .deb
docker-compose.yml            запуск контейнера
entrypoint.sh                 инициализация OnionMail, Tor, политик и front
cmd/om/                       CLI: setup, status, version, check, ap, voucher
cmd/front/                    веб-почта, прокси, темы, админ-панель
cmd/voucher/                  CLI выпуска/проверки voucher-кодов
internal/omcore/              конфигурация, состояние и управление OnionMail
internal/front/               сервер веб-интерфейса и страницы
internal/olang/               локализация
internal/omtui/               интерактивное меню setup
languages.json                переводы интерфейса
guide.md                      руководство администратора (5 языков)
theme/                        локальные изображения облаков и иконки тем
front.py                      Python front (не используется Docker-сборкой)
host_tor_setup.sh             публикация hidden service на хосте
onionmail_*.deb*              оригинальный пакет OnionMail и контрольная сумма
onionmail-reborn_*.deb*       собранный пакет OnionMail Reborn и контрольная сумма
.env.example                  шаблон конфигурации
AGENT.md                      памятка для ИИ-агентов, работающих с репозиторием
CHANGELOG.md                  история изменений
.github/workflows/ci.yml      CI: go vet/test и сборка Docker-образа
```

## Примечания

Это независимый форк, не связанный с onionmail.info.
Проект находится в стадии бета-тестирования, возможны баги.

## Скриншоты
--- главный экран ---
![главный экран](main-page.png)
--- настройки в tui (фиолетовые)---
![настройка tui](om-setup.png)
---  панель по /admin/server.html
![админ панель](ap.png)
---  панель по /admin/index.html
![админ панель](ap1.png)
