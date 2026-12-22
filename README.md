# Платформа аренды VPS

Курсовой проект МАИ по БД. Go + PostgreSQL. Виртуальные машины и платежи симулируются.

## Начало работы

Читайте [спецификацию](docs/specification.md), [модель БД](docs/database.md), [API](docs/openapi.yaml), [матрицу требований](docs/requirements.md) и [AGENTS.md](AGENTS.md).

```sh
cp .env.example .env
export JWT_SECRET="$(openssl rand -base64 32)"
docker compose up --build -d
curl http://localhost:8080/healthz
docker compose logs api
```

Статус API: Chi, pgx pool, login/JWT, bcrypt, middleware авторизации и ownership, health/readiness, CRUD каталога и пользователей. Восемь отчётов и обновление месячной выручки, аренда и биллинг. Для аналитики нужны миграции 001–006.

[Swagger UI](http://localhost:8080/swagger/) показывает полный контракт проекта.

Compose автоматически создаёт роли, применяет миграции и запускает API с отдельным app login.

Подробнее — в [инструкции БД](docs/db-run.md).

Настройки и проверки backend — [backend/README.md](backend/README.md).

## Мониторинг

Опциональный профиль `monitoring` включает Prometheus, Grafana и postgres-exporter.

Для существующего `.env` необходимо добавить `MONITOR_PASSWORD` согласно `.env.example`.

```sh
docker compose --profile monitoring up --build -d
```

| Компонент | Адрес |
|---|---|
| Prometheus | http://localhost:9090 |
| Grafana | http://localhost:3000 |
| Метрики API | http://localhost:8080/metrics |

При первом запуске Grafana используются стандартные credentials `admin/admin`, если не задано иное. Пароль необходимо изменить.

Источник данных и [дашборд VPS Platform Overview](http://localhost:3000/d/vps-platform-overview) автоматически настраиваются через provisioning.

Собираемые метрики:

- API: RPS, HTTP 5xx, средняя задержка, p50/p95/p99, активные запросы.
- PostgreSQL: доступность, подключения, commits и rollbacks.
- Go runtime: goroutines и использование heap.

Для сбора метрик PostgreSQL используется отдельный login с ролью `pg_monitor`.

Конфигурация мониторинга — [infrastructure/monitoring/](infrastructure/monitoring/).

### Проверка отказа БД

На локальном стенде:

```sh
docker compose stop db
curl -i http://localhost:8080/healthz
curl -i http://localhost:8080/readyz
```

API продолжает отдавать метрики, но readiness возвращает 503. Дашборд отражает недоступность PostgreSQL и рост доли HTTP 5xx.

Восстановление:

```sh
docker compose start db
curl -i http://localhost:8080/readyz
```

После восстановления доля ошибок может оставаться ненулевой в течение пяти минут из-за окна агрегации PromQL.

Мониторинг предназначен для локального стенда. Алертинг не предусмотрен.

## Правила работы

Локальные credentials не использовать на сервере. Задачи — GitHub Issues. Правила — [CONTRIBUTING.md](CONTRIBUTING.md).