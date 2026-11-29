# Changelog

Все заметные изменения проекта описываются здесь.
Формат основан на [Keep a Changelog](https://keepachangelog.com/ru/1.1.0/).

Версии OnionMail Reborn обозначаются `rebornX.Y[-Z]` поверх оригинальной
версии OnionMail `1.12.0` (например, `1.12.0+reborn0.6-1`).

## [Unreleased]

### Добавлено
- CI-воркфлоу `.github/workflows/ci.yml`: `go vet`, `go test` и сборка
  Docker-образа на каждый push и pull request.
- `AGENT.md` — памятка для ИИ-агентов: архитектура, инварианты, команды.
- `CONTRIBUTING.md` — как собирать, тестировать и оформлять изменения.
- Эндпоинт `GET /healthz/full` — JSON со состоянием ядра OnionMail
  (`core_up`), onion-адресом, админкой и аптаймом; обычный `/healthz`
  работает как раньше (только доступность front).
- Корректное декодирование `windows-1252` / `cp1252` в письмах (раньше
  обрабатывалось как latin1, символы 0x80–0x9F — «евро», «»», тире —
  декодировались неверно).
- Заголовок `X-Forwarded-For` передаётся в upstream HTTP OnionMail.
- Плавная остановка HTTP-сервера front по SIGTERM/SIGINT (graceful
  shutdown с таймаутом 15 с) — активные запросы больше не обрываются
  при рестарте контейнера.

### Изменено
- Лимиты тела запросов сведены к именованным константам:
  `MaxFormBody` (320 000 байт — обычные POST-формы) и `MaxProxyBody`
  (10 МБ — проксирование в upstream). Раньше числа 200k/300k/320k/10M
  были разбросаны по коду.
- README: исправлены обрывы текста (список поддерживаемых ECDSA-ключей),
  убрана лишняя запятая и мусорное слово в ограждении кода; таблица
  переменных `.env` дополнена `TOR_MODE`, `WEB_BIND`, `WEB_PORT`,
  `DEFAULT_THEME`; явно помечено, что SSH-ПортКонтроль работает только
  в `.deb`-установке (в контейнере нет root).
- `.env.example`: задокументированы `TOR_MODE` и `DEFAULT_THEME`.

## [reborn0.6-4] — 2026-11-24

- Текущая кодовая база (beta 0.6-4). Собранные `.deb`-пакеты в репозитории
  относятся к более ранней сборке `reborn0.6-1`.

## [reborn0.6] — 2026-10-27

### Добавлено
- Поддержка bridge-сети через `docker-compose.bridge.yml` и переменную
  `WEB_BIND` (коммит «Add configurable web bind for bridge networking»).
- Локальный placeholder-onion адрес, когда Tor отключён (коммит
  «Generate local placeholder onion when Tor is disabled»).
- Front продолжает работать, если ядро OnionMail не поднялось за отведённое
  время (коммит «Keep front running when core startup times out»).

## [reborn0.5 и ранее]

- См. историю коммитов; первые релизы серии beta 0.5 — переработанный
  веб-интерфейс, админ-панель, локализация на 5 языков, темы, ваучеры.
