# Платформа аренды VPS
Курсовой проект МАИ по БД. Go + PostgreSQL. Виртуальные машины и платежи симулируются.
## Начало работы
Читайте [спецификацию](docs/specification.md), [модель БД](docs/database.md), [API](docs/openapi.yaml), [матрицу требований](docs/requirements.md) и [AGENTS.md](AGENTS.md).
```sh
cp .env.example .env
docker compose up --build -d
curl http://localhost:8080/healthz
docker compose logs api
```
Статус: каркас; бизнес-операции, миграции и полноценные тесты ещё предстоит реализовать. Локальные credentials не использовать на сервере. Задачи — GitHub Issues. Правила — CONTRIBUTING.md.
