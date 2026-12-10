# Проверки документационного контракта #7

Дата: 2026-12-10. Ветка: `feat/7-api-sql-contracts`.
Проверки относятся к проекту документации, не к реализации бизнес-операций.

| Команда | Фактический результат |
|---|---|
| `gh issue view 7 --json number,title,body,state,assignees` | Issue #7 прочитан, OPEN; критерии: полные схемы/CRUD/auth/ошибки/фильтры/сортировка/пагинация, согласование SQL с DB |
| `/tmp/vps-openapi-venv/bin/python docs/evidence/check_contract.py` | PASS: OpenAPI 3.0.3; duplicate YAML keys; 48 operations; 988 resolved ref occurrences; 1348 schema/media examples; path parameters, security, coverage, 16 collection contracts |
| `make test` | Первый запуск не прошёл: стандартный Go build cache недоступен для записи |
| `GOCACHE=/tmp/vps-contract-go-cache make test` | Успех, exit 0: go test ./... и go vet ./...; пакет cmd/api сообщает `[no test files]` |
| `make config` | Не прошёл: Docker CLI не распознаёт `docker compose`, сообщает `unknown flag: --env-file`, exit Make 2 |
| `docker-compose --env-file .env.example config --quiet` | Эквивалентная проверка через доступный отдельный бинарник, exit 0; конфигурация не печаталась |
| `git diff --check` | Успех, exit 0 |

Валидатор `openapi-spec-validator==0.9.0`, `openapi-schema-validator==0.9.0`
и PyYAML установлены только в отдельный venv `/tmp/vps-openapi-venv`; зависимости
проекта не менялись. Первая загрузка была заблокирована сетевой песочницей,
повтор с разрешённым доступом успешен. Docker 29.1.3, отдельный Docker Compose v5.3.1.

Скрипт [check_contract.py](check_contract.py) сохраняет воспроизводимую проверку:
YAML без дублирующихся ключей, стандартная OpenAPI-валидация, разрешение всех
локальных ссылок, примеры с format checking, path-параметры, явный public/protected
security, уникальные operationId, наличие примеров ответов, покрытие операций и
коллекционные правила. Число примеров включает повторные вхождения общих схем
после разрешения ссылок, это не число различных сценариев.

Для повторения в отдельном окружении (не добавляя зависимость приложению):

```sh
python3 -m venv /tmp/vps-openapi-venv
/tmp/vps-openapi-venv/bin/pip install openapi-spec-validator==0.9.0
/tmp/vps-openapi-venv/bin/python docs/evidence/check_contract.py
GOCACHE=/tmp/vps-contract-go-cache make test
make config
# Если Compose установлен отдельным бинарником:
docker-compose --env-file .env.example config --quiet
git diff --check
```

Смысловая сверка: административный CRUD пяти сущностей, каталог, собственные VPS,
три сценария, wallet/ledger/invoices/topup, восемь отчётов и maintenance описаны.
Исходные контрольные примеры 3000/25%/3000 сохранены в testing.md и analytics.md.
SQL-функции, миграции, триггеры, конкурентность, фактические ответы бизнес-API и
контрольные отчёты на PostgreSQL **не запускались**: их реализация отсутствует.
Действующий /readyz stub пока возвращает plain text вместо целевого JSON.
Решения R1–R5 и предлагаемые служебные структуры ждут Backend + DB ревью;
прохождение проверки документа не означает согласование или выполнение #8–#11.
