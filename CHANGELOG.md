# Changelog

Все заметные изменения проекта описываются здесь.
Формат основан на [Keep a Changelog](https://keepachangelog.com/ru/1.1.0/).

Версии OnionMail Reborn обозначаются `rebornX.Y[-Z]` поверх оригинальной
версии OnionMail `1.12.0` (например, `1.12.0+reborn0.6-1`).

## [Unreleased]

### Добавлено
- Passwordless `sudo` для `debian-onionmail` в Docker-образе: административные
  команды (`om setup`, `om controlport ...`) выполняются через `sudo om ...`
  без пароля. Пароль root в образе заблокирован (стандарт Debian), поэтому
  `su` внутри контейнера работать не может; `sudo` и `docker exec -u root`
  — поддерживаемые способы получить uid 0.
- Экран первичной настройки окружения в `om setup`: пока `.env` остаётся
  стандартным (плейсхолдер `your-onion-address.onion` и т.п.), вместо
  обычного меню открывается список всех параметров окружения (NICK,
  DISPLAY_NAME, ONION_ADDRESS, TOR_MODE, TOR_IP/TOR_PORT, WEB_BIND,
  CAPTCHA_DISABLE, DEFAULT_THEME, sysop-пароли) с кнопками «Сохранить» и
  «Пропустить» внизу. «Сохранить» пишет значения в `om.json` (при старте
  они переэкспортируются через `om __boot-env`) и создаёт
  `/etc/onionmail/.env` — снимок для копирования в host `.env`. «Пропустить»
  открывает обычное меню `om setup`. Повторно экран открывается только пока
  окружение не настроено (флаг `env_configured`), а также из главного меню
  (пункт «Environment (.env)»).