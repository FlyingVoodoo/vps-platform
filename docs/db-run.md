# Запуск PostgreSQL 16 и API

## Автоматический запуск через Docker Compose

### Требования

- Docker
- Docker Compose v2
- OpenSSL

Все команды выполняются из корня проекта.

### Подготовка окружения

```sh
cp .env.example .env
openssl rand -base64 32
```

Полученное значение необходимо записать в `JWT_SECRET`
в файле `.env`.

### Запуск

```sh
docker compose up --build -d
```

Последовательность запуска сервисов:

1. `db` — инициализация PostgreSQL и проверка готовности.
2. `bootstrap` — создание ролей, логинов и настройка прав доступа.
3. `migrate` — применение SQL-миграций через Goose.
4. `api` — запуск приложения.

Сервисы `bootstrap` и `migrate` являются одноразовыми
(one-shot) контейнерами. API запускается только после
их успешного завершения.

### Проверка работоспособности

```sh
docker compose ps -a
docker compose logs migrate
curl --fail http://localhost:8080/healthz
curl --fail http://localhost:8080/readyz
```

Ожидаемые результаты:

- `db` и `api` имеют статус `healthy` после завершения запуска.
- `bootstrap` и `migrate` завершились с кодом 0.
- `/healthz` и `/readyz` возвращают HTTP 200.

Endpoint `/healthz` проверяет работоспособность API,
а `/readyz` дополнительно проверяет доступность PostgreSQL.

### Конфигурация

| Переменная | Назначение | Значение по умолчанию |
|---|---|---|
| `POSTGRES_DB` | Имя базы данных | `vps` |
| `POSTGRES_USER` | Администратор PostgreSQL | `vps_local` |
| `POSTGRES_PASSWORD` | Пароль администратора | `local_dev_only` |
| `POSTGRES_PORT` | Порт PostgreSQL на хосте | `5433` |
| `MIGRATOR_PASSWORD` | Пароль логина миграций | `local_migrator_only` |
| `APP_PASSWORD` | Пароль логина приложения | `local_app_only` |
| `API_PORT` | Порт API на хосте | `8080` |
| `DB_MAX_CONNS` | Максимальный размер пула соединений | `10` |
| `DB_TIMEOUT` | Тайм-аут операций с БД | `3s` |
| `JWT_SECRET` | Ключ подписи JWT | Обязательный |

### Безопасность

- PostgreSQL и API публикуются только на loopback-интерфейсе.
- API использует отдельный непривилегированный логин.
- Миграции выполняются отдельным логином.
- Административные права используются на этапе bootstrap.
- Файл `.env` исключён из Git.
- Пароли из `.env.example` предназначены только для
  локальной разработки.
- TLS для подключения к PostgreSQL в локальном окружении
  отключён.

Для production необходимо использовать отдельные секреты
и защищённые соединения.

Изменение `POSTGRES_PASSWORD` в `.env` не меняет пароль
администратора в уже инициализированной базе данных.

### Остановка

Остановка окружения с сохранением данных:

```sh
docker compose down
```

Полное удаление окружения вместе с данными:

```sh
docker compose down -v
```

Внимание: команда с флагом `-v` удаляет volume
PostgreSQL и все содержащиеся в нём данные.

## Ручной запуск SQL на PostgreSQL 16

Команды выполняются из корня проекта в выделенной БД.
ADMIN_DSN и MIGRATOR_DSN задаются в окружении.
Для тестов нужен отдельный пустой кластер или БД с
тестовыми ролями. Не используйте боевые DSN.

```sh
psql -X -v ON_ERROR_STOP=1 "$ADMIN_DSN" -f database/bootstrap.sql
goose -dir database/migrations postgres "$MIGRATOR_DSN" up
psql -X -v ON_ERROR_STOP=1 "$ADMIN_DSN" -f database/tests/constraints.sql
```

Bootstrap выполняет администратор. Он устанавливает btree_gist и заводит три
групповые роли NOLOGIN, если они отсутствуют. Platform отдельно выдаёт логину
миграций членство в vps_migrator с наследованием прав и возможностью SET ROLE,
логину приложения только vps_app. Мигратор наследует vps_owner, таблицы и
функции создаёт от его имени. Goose ведёт таблицу версий под своим логином.
Один логин миграций используется на всех шагах. Роли общие для кластера, они
и расширение сохраняются после отката схемы. Приложение не должно быть
владельцем БД или иметь права администратора. Пароли в Git не хранятся.

## Тест переноса данных

В другой пустой тестовой БД после bootstrap выполните следующие команды.

```sh
goose -dir database/migrations postgres "$MIGRATOR_DSN" up-to 1
psql -X -v ON_ERROR_STOP=1 "$ADMIN_DSN" -f database/tests/before_002.sql
goose -dir database/migrations postgres "$MIGRATOR_DSN" up-to 2
psql -X -v ON_ERROR_STOP=1 "$ADMIN_DSN" -f database/tests/after_002.sql
```

Миграция 002 сохраняет исходные поля и связь с кошельком. Отображаемое имя
существующей записи получает часть email до @. Для новых пользователей без
явно заданного имени пустая строка означает отсутствие подписи. HTTP-схема
не меняется. Откат 002 удаляет только добавленную колонку.