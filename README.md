# VPS Platform

![Go](https://img.shields.io/badge/Go-1.23-00ADD8?logo=go&logoColor=white)
![PostgreSQL](https://img.shields.io/badge/PostgreSQL-16-4169E1?logo=postgresql&logoColor=white)
![Docker Compose](https://img.shields.io/badge/Docker-Compose-2496ED?logo=docker&logoColor=white)
![Ansible](https://img.shields.io/badge/Ansible-deploy-EE0000?logo=ansible&logoColor=white)
![Prometheus](https://img.shields.io/badge/Prometheus-metrics-E6522C?logo=prometheus&logoColor=white)
![Grafana](https://img.shields.io/badge/Grafana-dashboards-F46800?logo=grafana&logoColor=white)
[![CI](https://github.com/FlyingVoodoo/vps-platform/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/FlyingVoodoo/vps-platform/actions/workflows/ci.yml)

Информационная система аренды VPS — командный курсовой проект МАИ по дисциплине «Базы данных». Виртуальные машины, вычислительные ресурсы и платежи моделируются в PostgreSQL; реального гипервизора и платёжного шлюза нет.

## Возможности

- Каталог регионов, вычислительных узлов, тарифов и истории цен.
- Аренда, продление и завершение VPS с атомарным изменением ресурсов и виртуального баланса.
- Счета, проводки, аудит, восемь аналитических отчётов.
- REST API с JWT, разграничением доступа и Swagger UI.
- Воспроизводимые миграции, тестовые данные, конкурентные эксперименты и исследование индексов.

## Архитектура

```mermaid
flowchart LR
    Client["Клиент / Swagger"] --> API["Go REST API"]
    API --> DB[("PostgreSQL 16")]
    Bootstrap["Bootstrap ролей"] --> DB
    Goose["Goose: миграции 001–007"] --> DB
    Exporter["postgres-exporter"] --> DB
    Prom["Prometheus"] --> API
    Prom --> Exporter
    Grafana["Grafana"] --> Prom
```

Go (Chi, pgx) отвечает за HTTP, авторизацию, валидацию и управление транзакциями. PostgreSQL обеспечивает бизнес-инварианты, блокировки, атомарные операции и аналитику. Мониторинг — опциональный профиль Compose.

[ER-диаграмма и 3НФ](docs/db-model.md) · [Модель данных](docs/database.md) · [Транзакции](docs/transactions.md)

## Быстрый запуск

Нужны Docker Engine / Docker Desktop, Docker Compose v2 и OpenSSL. Из корня репозитория на новом локальном стенде:

```sh
cp .env.example .env
openssl rand -base64 32
```

Запишите полученный ключ в `JWT_SECRET` в файле `.env`. Пример содержит только локальные тестовые пароли; для удалённого стенда задайте собственные секреты до первого запуска.

```sh
docker compose up --build -d
docker compose ps -a
curl --fail http://localhost:8080/healthz
curl --fail http://localhost:8080/readyz
```

Дождитесь готовности API. Контейнеры bootstrap и migrate должны завершиться с кодом 0. PostgreSQL сохраняет данные в именованном томе `pgdata`.

| Интерфейс | Локальный стенд | Удалённый через SSH |
|---|---|---|
| Swagger UI | http://localhost:8080/swagger/ | http://localhost:18080/swagger/ |
| OpenAPI | http://localhost:8080/openapi.yaml | http://localhost:18080/openapi.yaml |
| PostgreSQL | 127.0.0.1:5433 | Через SSH на сервере |

Для остановки используйте `docker compose down` без `-v`, чтобы сохранить данные.

[Подробная инструкция БД](docs/db-run.md) · [Backend и API](backend/README.md)

## Демонстрация и эксперименты

Через Swagger можно показать авторизацию, пополнение баланса, аренду, продление и завершение VPS, а также аналитические отчёты. Для исторических данных используйте [demo seed](docs/db-seed.md) на пустой БД; для входа потребуется подготовить тестовые bcrypt-хеши. Для аренды, продления и пополнения передавайте Idempotency-Key (UUID).

```sh
make test
make config
bash scripts/demo-db.sh race
bash scripts/demo-db.sh perf
```

Для двух последних команд нужны локальные psql, OpenSSL, awk, Go 1.23+ (race) и Python 3.10+ (perf). Они создают отдельные временные Compose-проекты и удаляют только их тестовые тома.

### Результаты исследования индексов

100 000 аренд, seed 42, PostgreSQL 16.10. Медианы пяти замеров на прогретом наборе:

| Запрос | До, мс | После, мс |
|---|---:|---:|
| Истекающие аренды | 21.376 | 0.813 |
| Выручка за период | 32.550 | 5.711 |
| История VPS пользователя | 14.122 | 0.139 |
| UPDATE | 18.287 | 29.161 |

Это результаты конкретного эксперимента, не гарантия производительности. Индексы увеличивают стоимость некоторых записей.

[Планы и buffers](docs/evidence/indexes.md) · [Конкурентность и rollback](docs/evidence/concurrency.md) · [Пакетная загрузка](docs/evidence/large.md) · [Проверки БД](docs/evidence/db-validation.md)

## Эксплуатация

```sh
docker compose --profile monitoring up --build -d
```

| Компонент | Локальный стенд | Удалённый через SSH |
|---|---|---|
| Prometheus | http://localhost:9090 | http://localhost:19090 |
| Grafana | http://localhost:3000 | http://localhost:13000 |
| Метрики API | http://localhost:8080/metrics | http://localhost:18080/metrics |

Для существующего окружения добавьте `MONITOR_PASSWORD` из примера с собственным значением. Grafana автоматически получает источник данных и дашборд; при первом входе admin/admin смените пароль. Порты опубликованы только на loopback.

### Удалённый доступ

После развёртывания на сервере откройте туннель с клиентской машины, заменив `user@host` на доступный SSH-адрес:

```sh
ssh -N -o ExitOnForwardFailure=yes \
  -L 18080:127.0.0.1:8080 \
  -L 13000:127.0.0.1:3000 \
  -L 19090:127.0.0.1:9090 \
  user@host
```

Первые порты относятся к клиентской машине, последние — к серверу. Разные порты позволяют одновременно использовать локальный и удалённый стенды. Туннель должен оставаться открытым; для доступа из другой сети необходим доступный SSH-маршрут до сервера.

[Ansible: развёртывание на Fedora](infrastructure/ansible/README.md) · [Эксплуатация и мониторинг](docs/infrastructure.md)

## Структура

| Каталог | Содержание |
|---|---|
| [backend/](backend/) | Go API, авторизация, pgx, тесты |
| [database/](database/) | Миграции, SQL, seed, проверки |
| [infrastructure/](infrastructure/) | Ansible и мониторинг |
| [scripts/](scripts/) | Запуск экспериментов и SQL-тестов |
| [tests/](tests/) | Конкурентность и производительность |
| [docs/](docs/) | Модель, контракты, методика и результаты |

## Команда

| Участник | Зона ответственности |
|---|---|
| [huntuzavvvr](https://github.com/huntuzavvvr) | Database: модель, миграции, SQL, аудит, seed |
| [pozercpp](https://github.com/pozercpp) | Backend: REST API, авторизация, бизнес-сценарии, тесты |
| [FlyingVoodoo](https://github.com/FlyingVoodoo) | Platform: Compose, CI, пакетная загрузка, конкурентность, индексы, мониторинг, Ansible |

Распределение зон ответственности уточняется индивидуальными отчётами и историей PR.

[Спецификация](docs/specification.md) · [Требования преподавателя](docs/requirements.md) · [OpenAPI](docs/openapi.yaml) · [Правила разработки](CONTRIBUTING.md)
