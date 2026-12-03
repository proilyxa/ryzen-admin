# Ryzen Admin

Веб-панель для лимитов мощности AMD Ryzen на Linux на основе
[RyzenAdj](https://github.com/FlyGoat/RyzenAdj). Один Go-бинарь со встроенным
React-фронтом: открываешь `http://<хост>:3007`, видишь, с чем процессор работает сейчас,
и меняешь это.

English: [README.md](README.md). Подробное руководство на русском: [docs/ru/guide.md](docs/ru/guide.md).

![Вкладка «Управление»: пресеты и текущие лимиты](docs/screenshots/control.webp)

## Возможности

- **Лимиты мощности:** пресеты eco / balance / performance, свои пресеты и ручной ввод любых опций RyzenAdj.
- **Сверка:** снова применяет выбранный режим, если прошивка откатила лимиты, например после сна.
- **Заводские значения:** читаются при загрузке хоста, значения выше них требуют подтверждения, возврат без перезагрузки.
- **Бенчмарк:** встроенная нагрузка или `stress-ng`, живые графики, автостоп по температуре, история для сравнения пресетов.
- **Андервольт (Curve Optimizer):** смещения для всех ядер и iGPU с защитой от цикла перезагрузок.
- **Частота:** потолок частоты, буст и профиль (governor + EPP) через cpufreq.
- **Кривые вентиляторов** через hwmon, для каждого канала; **интерфейс на русском и английском**, работает без интернета.

Подробнее: [docs/features.md](docs/features.md) (на английском) или [руководство](docs/ru/guide.md).

<table>
  <tr>
    <td width="50%"><img src="docs/screenshots/benchmark.webp" alt="Бенчмарк"><br><sub>Бенчмарк</sub></td>
    <td width="50%"><img src="docs/screenshots/fan.webp" alt="Вентилятор, своя кривая"><br><sub>Вентилятор: своя кривая</sub></td>
  </tr>
  <tr>
    <td width="50%"><img src="docs/screenshots/frequency.webp" alt="Частота"><br><sub>Частота</sub></td>
    <td width="50%"><img src="docs/screenshots/undervolt.webp" alt="Андервольт"><br><sub>Андервольт</sub></td>
  </tr>
</table>

<img src="docs/screenshots/mobile.webp" alt="Мобильный вид" width="240">

Скриншоты — английского интерфейса; язык переключается в «Настройках».

## Поддерживаемое железо

- Мобильные Ryzen, которые поддерживает RyzenAdj v0.19.0: Raven Ridge, Picasso, Dali, Renoir, Lucienne, Cezanne, Van Gogh (Steam Deck), Rembrandt, Mendocino, Phoenix, Hawk Point, Dragon Range, Krackan Point, Strix Point, Strix Halo, Fire Range ([список](https://github.com/FlyGoat/RyzenAdj/wiki/Supported-Models)).
- Десктопные Ryzen (AM4/AM5) RyzenAdj не поддерживает.
- Проверено только на Ryzen 7 PRO 8845HS (Hawk Point); на других семействах панель показывает, какие опции прошивка не принимает.
- Только Linux x86_64. Windows пока нет.

## Предупреждение

- **На свой риск.** Панель меняет параметры мощности, тока, температуры и напряжения процессора.
- **Нестабильный андервольт роняет весь хост** вместе со всеми VM, даже в простое.
- **Пароля нет.** Только доверенная домашняя сеть; не открывайте порт 3007 в интернет.

## Установка

Оба способа — от root на хосте с Ryzen. ryzenadj нужен доступ к `/dev/mem` (параметр
ядра `iomem=relaxed`) или модуль `ryzen_smu`, см.
[docs/troubleshooting.md](docs/troubleshooting.md) (на английском).

### Docker Compose

Сохраните как `docker-compose.yml` в пустой папке (например, `/opt/ryzen-admin`):

```yaml
services:
  ryzen-admin:
    # Prebuilt image from GitHub Packages. Update: `docker compose pull && docker compose up -d`.
    # A locally built image: RYZEN_ADMIN_IMAGE=ryzen-admin:local (in the environment or .env).
    image: ${RYZEN_ADMIN_IMAGE:-ghcr.io/proilyxa/ryzen-admin:latest}
    platform: linux/amd64
    container_name: ryzen-admin
    restart: unless-stopped
    # ryzenadj reaches the CPU's SMU through /dev/mem (or the ryzen_smu module), and fan
    # control writes to /sys/class/hwmon: both need full access to host devices.
    privileged: true
    ports:
      - "3007:3007"            # no password: never expose this port to the internet
    environment:
      ADDR: ":3007"
      DATA_DIR: "/data"        # state.json: presets, settings, selected mode
      # RYZENADJ_FAKE: "1"     # demo mode without hardware
    volumes:
      - ./data:/data
```

```bash
docker compose up -d
```

Обновить: `docker compose pull && docker compose up -d`. Если управляете вентилятором,
лучше нативная установка ([почему](docs/fan-control.md#docker-and-fans), на английском).

### Нативно (systemd)

Скачайте архив из [GitHub Releases](https://github.com/proilyxa/ryzen-admin/releases)
(в нём есть подходящий `ryzenadj`) и запустите `install.sh`:

```bash
VER=v0.1.0   # нужный релиз
curl -fLO "https://github.com/proilyxa/ryzen-admin/releases/download/$VER/ryzen-admin-$VER-linux-amd64.tar.gz"
mkdir -p /root/applications
tar -xzf "ryzen-admin-$VER-linux-amd64.tar.gz" -C /root/applications
/root/applications/ryzen-admin/install.sh
```

Обновить: распаковать новый архив поверх той же папки и снова запустить `install.sh`
(`.env` и `state.json` сохраняются). Удалить: `./uninstall.sh` в этой папке.
Собрать и разложить самому: [docs/deploy.md](docs/deploy.md) (на английском).

Затем откройте `http://<хост>:3007`.

## Демо

Железо имитируется, на машине ничего не меняется:

```bash
docker run --rm -p 3007:3007 -e RYZENADJ_FAKE=1 ghcr.io/proilyxa/ryzen-admin:latest
```

## Конфигурация

Переменные окружения или `.env` рядом с бинарём ([шаблон](deploy/.env.example)).
Всё остальное настраивается в веб-интерфейсе и хранится в `state.json`.

| Переменная | По умолчанию | Что делает |
|---|---|---|
| `ADDR` | `:3007` | адрес и порт HTTP |
| `DATA_DIR` | папка бинаря (`/data` в образе) | где лежит `state.json` |
| `RYZENADJ_PATH` | рядом с бинарём, затем `PATH` | путь к `ryzenadj` |
| `RYZENADJ_FAKE` | — | `1` — демо-режим |
| `RYZENADJ_FAKE_REJECT` | — | только в демо: ключи опций через запятую, в которых имитация отказывает |
| `STRESS_NG_PATH` | `PATH` | путь к `stress-ng` для бенчмарка |

## Документация

- [Подробное руководство на русском](docs/ru/guide.md) — все функции и HTTP API
- [Features](docs/features.md) (на английском) — сверка, заводские значения, бенчмарк, андервольт и восстановление, частота, ограничения
- [Fan control](docs/fan-control.md) (на английском) — драйвер it87, каналы, режимы, защита
- [Troubleshooting](docs/troubleshooting.md) (на английском) — доступ к `/dev/mem`, отказы и потолки прошивки
- [Deploy](docs/deploy.md) (на английском) — сборка и деплой через ssh/rsync
- [Development](docs/development.md) (на английском) — команды, Dockerfile, CI и релизы, обновление ryzenadj

## Лицензия

[MIT](LICENSE). [RyzenAdj](https://github.com/FlyGoat/RyzenAdj) — LGPL-3.0; бинарь `ryzenadj`
собирается отдельно из неизменённых исходников и вызывается как внешняя программа, без линковки.
