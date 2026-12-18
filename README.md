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
Статус API: Chi, pgx pool, login/JWT, bcrypt, middleware авторизации и ownership,
health/readiness, CRUD каталога и пользователей. Восемь отчётов и обновление
месячной выручки требуют миграций 001–006 из PR #32. Бизнес-операции HTTP — задача #10.
[Swagger UI](http://localhost:8080/swagger/) показывает полный контракт проекта.
Для `/readyz` и login примените миграции и настройте отдельный app login и
`DATABASE_URL` по [инструкции БД](docs/db-run.md). Пример DSN не содержит пароля
и не создаёт роль автоматически; автоматизация запуска БД относится к #12.
Настройки и проверки backend — [backend/README.md](backend/README.md).
Локальные credentials не использовать на сервере. Задачи — GitHub Issues. Правила — CONTRIBUTING.md.
