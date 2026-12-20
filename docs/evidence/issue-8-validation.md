# Issue #8 — фактические проверки

Дата: 18.12.2026 (Europe/Moscow). Ветка: `feat/8-api-auth`.
Локальная база ветки совпадала с `origin/main` (`3316f66`) после fetch.

| Проверка | Результат |
|---|---|
| `make test` | PASS: unit-тесты и `go vet ./...` |
| `make config` | PASS: Compose config с `.env.example` |
| `gofmt -l backend`, `git diff --check` | Без замечаний |
| `cd backend && GOTOOLCHAIN=go1.23.12 go test ./...` | PASS на Go 1.23.12; optional DB-тест без DSN пропущен |
| `python3 docs/evidence/check_issue8.py` | PASS: PostgreSQL 16, все текущие миграции, race + интеграционные тесты, HTTP smoke |
| `docker compose --env-file .env.example build api` | Не выполнена сборка: Docker Hub недоступен (`connect: network is unreachable` при загрузке метаданных golang/alpine), до компиляции не дошло |

Основной toolchain локальных проверок — Go 1.26.8, дополнительно проверен Go 1.23.12,
совместимый с `golang:1.23-alpine` в Dockerfile. Успешные Go-тесты не выдаются
за успешную Docker-сборку. В CI оставлена сборка и проверка `/healthz` через Compose;
для неё генерируется временный JWT_SECRET без сохранения в репозитории.

Первый CI run `50182408590` успешно собрал Docker-образ, но smoke curl получил
`Connection reset by peer` сразу после старта контейнера. В smoke добавлены
ограниченные повторы `--retry-all-errors`, общий предел 45s и 5s на запрос;
постоянная ошибка по-прежнему завершает проверку неуспешно. Финальный статус — в PR.

## Воспроизведение проверки PostgreSQL и HTTP

Нужны Go, Python 3, psql и PostgreSQL 16 в `/usr/lib/postgresql/16/bin`.
Запуск от обычного пользователя из корня:

```sh
python3 docs/evidence/check_issue8.py
```

Сценарий сам создаёт отдельный кластер в приватном временном каталоге, без TCP
listener БД, применяет `database/bootstrap.sql` и Up-секции всех текущих миграций
через psql в отдельных транзакциях. Это проверка SQL схемы, не тест Goose runner.
Создаёт временный LOGIN только с членством в vps_app для HTTP-проверки. Секрет JWT
генерируется в памяти. По завершении останавливает только созданные им процессы.
Временный каталог сохраняется для диагностики; его не добавлять в Git.

Фактический результат последнего запуска:

```text
go test -race ./...: PASS (включая TestPostgresAuth с TEST_DATABASE_URL)
TestPostgresAuth: PASS, 0.50s
HTTP with app-only login: health 200, readiness 200, unknown credentials 401
DB stopped: health 200, readiness 503, login 503
DB restarted: readiness recovered to 200 without restarting API
SIGTERM: clean API shutdown (exit 0)
```

TestPostgresAuth вставляет синтетические данные с rollback, затем работает под
`SET LOCAL ROLE vps_app`: чтение пользователя, параметризация email, ownership,
успешный login, изменение роли и disabled. Это использует текущие миграции 001/002,
без изменения схемы. Unit-тесты дополнительно проверяют границы JWT/паролей,
неизвестные/неверные входные данные, таймаут readiness, безопасные ошибки и запрет
чужого VPS для user и admin. Пароль, DSN и хеши не попадают в HTTP-ошибки.

## Границы результата

В #8 включены health, readiness, login и переиспользуемые middleware авторизации,
роли и ownership. Защищённые бизнес-маршруты относятся к #9–#11; middleware проверены
на тестовых маршрутах. SQL-функции бизнес-операций должны повторно проверять
ownership/disabled под своими блокировками. Автоматическое создание app-login,
миграционный запуск и seed в Compose остаются #12/#6. Публичные API/SQL-контракты
и миграции не менялись. Issue не закрывается до ревью и выполнения приёмки.
