# Запуск SQL на PostgreSQL 16

Команды выполняются из корня проекта в выделенной БД. ADMIN_DSN и MIGRATOR_DSN
задаются в окружении. Для тестов нужен отдельный пустой кластер или БД с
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
