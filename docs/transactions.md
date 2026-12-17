# SQL-контракт и транзакции — проект для Backend + DB

Существующий контракт: SQL обеспечивает атомарность и инварианты; Go выполняет
BEGIN/COMMIT/ROLLBACK. Ни функция, ни процедура не коммитит. Базовый уровень
READ COMMITTED, с блокировками строк и условными изменениями. Всё ниже с точными
сигнатурами/служебными структурами — предложение R3/R4 из
[contract-review.md](contract-review.md), а не реализованная миграция.

## Предлагаемые сигнатуры PostgreSQL

Имена схемы здесь public для однозначного вызова. Если DB выберет отдельную схему,
её нужно одновременно изменить в этом контракте и SQL grants.

```sql
public.rent_instance(
    p_actor_id bigint, p_request_id uuid, p_region_id bigint,
    p_plan_id bigint, p_name text, p_days integer
) RETURNS TABLE (result jsonb, replayed boolean)

public.extend_rental(
    p_actor_id bigint, p_request_id uuid, p_instance_id bigint, p_days integer
) RETURNS TABLE (result jsonb, replayed boolean)

public.terminate_instance(
    p_actor_id bigint, p_instance_id bigint
) RETURNS TABLE (result jsonb, replayed boolean)

public.topup_wallet(
    p_actor_id bigint, p_request_id uuid, p_user_id bigint, p_amount_minor bigint
) RETURNS TABLE (result jsonb, replayed boolean)
```

Каждая функция возвращает **ровно одну строку**, никогда NULL result. Все параметры
NOT NULL по проверке функции, bigint ID >0, p_days 1..365, p_amount_minor >0,
p_name 1..100 символов и содержит не-пробельный символ. UUID должен быть валидным;
null не означает отсутствие идемпотентности. Имена не trim/normalize.

`result` содержит ровно публичную JSON-структуру OpenAPI: rent/extend — RentalResult,
terminate — Instance, topup — TopupResult. Внутренние SQL timestamps преобразуются
в RFC3339 UTC Z, деньги остаются JSON-целыми. Вложенный rental имеет id/starts_at/
ends_at/closed_at. Invoice содержит id/rental_id/plan_price_id/period_start/
period_end/daily_price_minor/days/total_minor/created_at; wallet — user_id/
balance_minor/currency=RUB. Полный состав всех сущностей — components/schemas;
password_hash, request_id, fingerprints не включаются. Это предложение JSONB
позволяет хранить исходный результат без повторного JOIN к изменяемым данным.
Go не достраивает и не перечитывает изменяемые поля перед отправкой ответа.

`replayed=false` — изменение выполнено; true — result восстановлен из записи
идемпотентности. Для terminate true означает «уже terminated», result актуальный,
не исторический. replayed — внутренний флаг, не поле HTTP и не отдельный статус.
HTTP фиксирован по функции: rent 201, остальные 200; повтор имеет тот же статус.
Go отправляет тело только после подтверждённого COMMIT. JSON сериализация может
менять порядок ключей; статус и значения тела должны совпадать с первым ответом.

## Предусловия, изменения и постусловия

Во всех функциях SQL проверяет существование и disabled actor; topup требует
role=admin, остальные требуют ownership по actor_id даже для admin. p_actor_id
передаётся доверенным repository из проверенного JWT, а не из HTTP body. SQL
не доверяет переданным суммам списания, узлу или цене: их выбирает сама функция.
Проверки, ограничения и условные UPDATE остаются в БД даже при HTTP-валидации.
Для отказа — RAISE с согласованным кодом, не частичный успех и не пустая строка.

| Функция | Предусловия после блокировок | Изменения одной транзакции | Постусловия |
|---|---|---|---|
| rent_instance | Регион/тариф существуют и enabled; узел enabled в регионе, хватает всех ресурсов; текущая цена; баланс >= price*days | Выбор узла, резерв used_*, instance active, rental, оплаченный invoice, отрицательный charge, списание wallet, created event, idempotency result | Один instance/rental/invoice/charge/event; баланс >=0; ресурсы <= total; ends_at=starts_at+days*24h |
| extend_rental | Свой instance active, closed_at NULL, ends_at>t_op, текущая цена, хватает денег | invoice [старый ends_at, новый ends_at), charge, баланс, ends_at, extended event, idempotency result | Тот же rental и ресурсы, ends_at увеличен ровно на days*24h, один новый invoice/charge |
| terminate_instance | Свой instance существует; active или уже terminated | При активной аренде меняются instances.terminated_at, rental.closed_at, used_* минус ресурсы тарифа, один terminated event | Ресурсы освобождены ровно один раз; баланс/оплаченные invoices не меняются; повтор не создаёт event |
| topup_wallet | Actor admin; получатель существует с wallet, может быть disabled; сумма >0 и итог не переполняет bigint | Положительный topup ledger, увеличение balance, idempotency result | Один ledger; баланс увеличен ровно на amount; invoice не создаётся |

`t_op` фиксируется через clock_timestamp() **после ожидания блокировок**, перед
проверкой срока и цены. Период цены содержит t_op по [valid_from,valid_to).
Продление неистёкшего VPS допускается при disabled каталоге. starts_at нового
rental, время списания и события равны t_op. В `v_invoices` значение created_at
берётся из списания. При extend created_at=t_op, period_start=старый ends_at. Завершение устанавливает
terminated_at=closed_at=t_op, не переписывает оплаченный ends_at. SQL проверяет
умножение и сложение на numeric до приведения к bigint, а не допускает wraparound.
Баланс/ресурсы и ledger сверяемы; один charge на invoice, оплаченные счета неизменяемы.

## Порядок блокировок и конкуренция

Исходный относительный порядок сохраняется: wallet → instance/rental →
node_resources. Предлагаемые уточнения для сериализации auth, цены и ключа:

1. users участвующих actor/получателя: `FOR SHARE` по id ASC. Это не конфликтует
   между бизнес-операциями, но блокирует параллельный disable/role update.
   Административный user PATCH/DELETE берёт эту строку `FOR UPDATE` и не захватывает
   затем каталог/instance. Если actor отсутствует/disabled — отказ прежде replay. Disabled-получатель
   topup разрешён; отсутствие получателя — бизнес-проверка после проверки ключа.
2. Для rent/extend/topup захватить/создать глобальную запись request_id
   (INSERT ... ON CONFLICT, затем `FOR UPDATE`). До кошелька и всех денежных изменений.
   Проверить actor/operation/target/payload; для совпадения сразу вернуть result.
3. wallet получателя/владельца `FOR UPDATE`, если функция меняет деньги.
4. Существующий instance `FOR UPDATE`, затем его rental `FOR UPDATE`.
   Ownership и состояние повторно проверяются под блокировкой.
5. Ссылочные строки каталога: regions → plans → plan_prices → compute_nodes,
   внутри класса id ASC. Для чтения `FOR SHARE`. Изменение price обязано сначала
   взять plan `FOR UPDATE`; этим предотвращаются новые интервалы/смена цены во
   время продажи, когда одной блокировки строки цены недостаточно. Административный
   CRUD следует этому же порядку и не берёт затем wallet/instance. Продажа/продление
   берёт plan SHARE, затем все его plan_prices SHARE по id ASC (включая будущие),
   и фиксирует t_op после всех ожиданий, включая ресурсы. Текущую цену выбирает
   из этого защищённого набора по окончательному t_op: граница интервала могла
   пройти во время ожидания. Plan lock запрещает конкурентную вставку интервала.
6. node_resources `FOR UPDATE`, узлы в id ASC. Для rent пробовать enabled узлы
   региона по id ASC; ждать блокировку, повторно проверить capacity. Не использовать
   SKIP LOCKED для rent, чтобы занятый lock не давал ложное «нет ресурсов».
   Условный UPDATE проверяет одновременно used_cpu+cpu<=total_cpu, аналогично RAM/disk.
   Если узел не подошёл, следующий кандидат; ноль подходящих — insufficient_resources.

Для rent блокировки compute_nodes кандидатов берутся по id ASC **до** любых
node_resources; нельзя после блокировки ресурсов первого узла брать строку
compute_nodes второго. Это простой, пусть более ограничивающий параллелизм,
вариант для P0. SQL может сузить число кандидатов только без нарушения порядка.
Для terminate план читается для размера ресурсов (использованный план неизменяем),
затем node_resources. Завершение не берёт wallet. Повторный terminate блокирует
instance/rental, обнаруживает terminated и возвращает результат без иных изменений.
Admin capacity PATCH берёт compute_nodes, затем node_resources. Триггеры и
служебные функции обязаны придерживаться того же порядка; DB подтверждает его
на двух соединениях. Ошибка и любой неуспех после первого изменения откатывают всё.

Конкурентные extend/terminate сериализуются на instance/rental: если extend первый,
terminate завершает уже продлённую аренду без возврата; если terminate первый,
extend получает rental_not_active и ничего не списывает. Для auto-expire после
ожидания обязательно повторно проверить ends_at<=cutoff: успешное продление может
исключить строку из пачки. Нельзя завершать по устаревшему SELECT вне блокировки.

## Идемпотентность

UUID глобально уникален для всех трёх операций и всех actors. Это минимальный
вариант, совместимый с уже заданными UNIQUE invoices.request_id и
wallet_transactions.request_id. Область не составная `(user,operation,key)`:
тот же UUID у другого actor/operation даёт 409, не создаёт новую операцию и
не раскрывает сохранённый результат. UUID связывается с actor, видом операции,
целевым ресурсом и нормализованным payload. HTTP body не позволяет actor_id.

| Операция | Полный отпечаток |
|---|---|
| rent | version=1, operation=rent_instance, actor_id, region_id, plan_id, name (точная строка), days |
| extend | version=1, operation=extend_rental, actor_id, instance_id из path, days |
| topup | version=1, operation=topup_wallet, actor_id admin, user_id получателя из path, amount_minor |

SQL строит канонический JSONB из **типизированных аргументов**, не raw JSON bytes;
порядок ключей, пробелы и JSON escape незначимы. Числа должны быть целыми по HTTP
схеме. Имена не trim/normalize, поэтому изменение строки меняет отпечаток.
Цена, выбранный узел, баланс, t_op, JWT и заголовки не входят в payload: их изменение
не превращает старый запрос в новый. Ключ — идентификатор записи, не часть payload.
Достаточно сравнения canonical JSONB; криптографическое расширение PostgreSQL
не требуется. Если DB хранит hash, полное payload-сравнение всё равно обязательно.

Предлагаемая **служебная** таблица (только на DB-ревью): request_id uuid PK,
actor_id bigint FK users, operation text CHECK rent_instance/extend_rental/topup_wallet,
fingerprint jsonb, result jsonb nullable только пока транзакция работает,
created_at timestamptz. FK ON DELETE/UPDATE RESTRICT. Финальный result обязателен
до COMMIT: DB должен обеспечить запрет фиксации незавершённой записи, например
deferred constraint trigger. Запись ключа, доменные изменения и result сохраняются
в одной транзакции. Нет TTL/очистки в P0: удаление ключа позволило бы повторное
списание. Публичный HTTP-статус выводится из неизменяемого operation; не нужен столбец
HTTP status. Изменение формата снимка требует явной совместимой миграции.

Повтор с тем же payload после auth/ownership возвращает исходный result и тот же
201/200. Не нужно заново проверять текущую цену/баланс/active для успешного replay:
это ошибочно превратило бы успешное старое действие в новый отказ. Для чужого VPS
ownership по-прежнему проверяется до выдачи снимка. Повтор с другим payload —
409 idempotency_conflict, даже если операция другого вида. Ответ не содержит
информацию о владельце конфликта.

При конкурентном одинаковом ключе второй INSERT/lock ждёт исхода первого.
После COMMIT первого второй читает заполненную запись и возвращает replay; при
другом payload — 409. После ROLLBACK первого записи нет: второй вправе выполнить
операцию как новую. Конфликтующий INSERT не означает бизнес-ошибку UNIQUE сам
по себе. После ожидания запрос читает новую версию в READ COMMITTED.
Бизнес-ошибки и 5xx не кэшируются: их транзакция откатывается, ключ свободен.
Откат после заполнения result также удаляет запись и все изменения.

Terminate не требует ключа: условный переход active→terminated и блокировка строки
обеспечивают повторяемость. Его повторный HTTP 200 может отличаться актуальным
name после PATCH, но не создаёт второго освобождения или события.

## Ошибки SQL → HTTP

Предлагается использовать явные custom SQLSTATE в RAISE (не разбирать текст
сообщения PostgreSQL). detail/context наружу не выходят. Маппинг согласует DB:

| SQLSTATE | API code | HTTP | Где |
|---|---|---|---|
| P1001 | validation_error | 400 | Все функции: неверные аргументы |
| P1002 | not_found | 404 | Actor/target/каталог отсутствует или чужой VPS; отсутствие actor на HTTP отсекается как 401 |
| P1003 | user_disabled | 403 | Все функции |
| P1004 | forbidden | 403 | topup/maintenance не admin |
| P1005 | catalog_disabled | 409 | rent |
| P1006 | price_unavailable | 409 | rent/extend |
| P1007 | insufficient_funds | 409 | rent/extend |
| P1008 | insufficient_resources | 409 | rent |
| P1009 | rental_not_active | 409 | extend |
| P1010 | rental_expired | 409 | extend |
| P1011 | idempotency_conflict | 409 | rent/extend/topup |
| P1012 | amount_overflow | 409 | rent/extend/topup, суммы отчётов |

Для CRUD предлагаются следующие стабильные имена и коды (DB подтверждает их
в миграциях; Backend не классифицирует исключения по тексту):

| SQLSTATE / constraint name | API code | HTTP |
|---|---|---|
| 23505 / users_email_key | email_conflict | 409 |
| 23505 / regions_code_key, plans_code_key | code_conflict | 409 |
| 23505 / compute_nodes_name_key | name_conflict | 409 |
| 23P01 / plan_prices_no_overlap | price_overlap | 409 |
| P1014 (явный исторический запрет) | history_conflict | 409 |
| P1015 (явная проверка capacity) | capacity_conflict | 409 |
| P1013 (занятый refresh lock) | refresh_in_progress | 409 |

Отсутствующую ссылочную сущность для nodes/prices CREATE SQL проверяет явно под
lock и сообщает P1002/not_found. Параметры CHECK проверяются явно с P1001; ограничения
таблиц остаются дополнительной защитой. Не всякий 23505/23503/23514 означает ожидаемую
ошибку API: неизвестное имя ограничения или нарушение инварианта из-за бага —
500 internal_error и полный rollback. Имена в таблице — предложение к схеме,
не утверждение о наличии уже созданных constraints.

## BEGIN/COMMIT/ROLLBACK и retry

Go начинает транзакцию, вызывает ровно одну составную функцию, считывает одну
строку, COMMIT и только затем HTTP success. При SQL-ошибке — ROLLBACK. Функции не
выполняют внешних действий. Аудит/ledger/events также входят в ту же транзакцию.
Роли приложения ограничены SELECT/EXECUTE и нужным CRUD: никакого прямого изменения
ledger/resources/invoices. SECURITY DEFINER только с фиксированным search_path,
квалифицированными объектами, REVOKE PUBLIC и минимальным владельцем.

Для SQLSTATE 40001/40P01, включая отказ COMMIT с явным таким кодом: максимум
**3 попытки всего**, новая BEGIN на каждую, тот же actor/аргументы/request_id.
После rollback задержки случайно 20..50 ms, затем 50..100 ms; при отмене HTTP
context не повторять. Retry всей операции, не последнего statement. Исчерпание —
503 transaction_retry_exhausted. Бизнес-ошибки, constraint failures, прочие SQLSTATE
не повторяются. Недоступность БД — 503 database_unavailable; неожиданное — 500.

Обрыв соединения во время COMMIT имеет неопределённый исход, это не 40001/40P01.
Автоматически повторять с новым UUID запрещено. Вернуть 503 database_unavailable,
если ответ ещё возможен; клиент повторяет с прежним ключом. SQL гарантирует
восстановление исходного результата либо выполнение после отката. Ограничения
retry не заменяют дедупликацию. Для terminate повтор безопасен и без ключа.

## Завершение истёкших аренд (предложение R4)

```sql
public.expire_rentals(p_actor_id bigint, p_limit integer DEFAULT 20)
RETURNS TABLE (result jsonb)
```

Вызывается только maintenance endpoint, проверяет active admin. p_limit 1..100;
cutoff=transaction_timestamp() фиксируется на попытку. Возвращает ExpireResult
из OpenAPI. Выбирает до limit active с ends_at<=cutoff по instance.id ASC, сначала
блокирует **все** instance/rental пачки в порядке id, затем все нужные catalog rows,
затем node_resources в порядке node_id ASC. Общие пользователи не блокируются:
операция действует от admin и завершает также аренды disabled пользователей.
До перехода повторно проверяет срок под lock. Внутренний SQL helper использует тот
же переход и event, что terminate_instance, но с admin-проверкой и cutoff вместо
ownership. Это не публичный способ вызвать terminate_instance за другого user.
Нельзя просто вызывать функцию для каждого VPS подряд с чередованием instance и
node_resources: это нарушает порядок блокировок пачки.

Вся пачка атомарна. Возвращаются только реально завершённые экземпляры, processed
равен длине items; has_more — EXISTS оставшихся подходящих строк после изменений.
Отсутствие строк — 200 с пустым items. Повтор после обрыва может завершить следующую
пачку, но никогда не освободит тот же VPS второй раз. Scheduler не обязателен:
периодический вызов может делать существующий admin-клиент, публичных секретных
maintenance endpoints нет.

## Обязательные эксперименты реализации

Два независимых соединения, узел 8192 MiB свободно, два запроса по 6144. На
изолированной тестовой схеме показать ошибочную check-then-write реализацию и
нарушение инварианта/отклонение ограничением; затем исправленную, один успех и
один конфликт при отсутствии других узлов. Повторить с обратным порядком.
Проверить баланс, ledger, invoices, resources, events. Искусственная ошибка после
первого изменения откатывает все таблицы и ключ. Не использовать sleep как
единственную синхронизацию: барьер/явные блокировки. Отдельно проверить оба порядка
extend/terminate и extend/expire, одинаковые/разные payload одного UUID на двух
соединениях, потерю ответа после COMMIT и retry 40001/40P01. Это требования к
будущим тестам, а не результаты их запуска.
