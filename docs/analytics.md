# Аналитика и materialized view — проект R5/R4

Все восемь GET `/api/v1/reports/<name>` — только active admin. Отдельные пути
сохраняют имена исходного `/reports/{name}`, но позволяют типизировать каждый
результат. Неизвестный путь — 404 not_found. Полный состав/типы строк и query enum
в [OpenAPI](openapi.yaml). Все отчёты — `{items,total,limit,offset}`, limit 1..100
(default 20), offset>=0. Агрегация, HAVING и окна вычисляются **до** пагинации;
total считает строки результата, не исходные invoices. В пустом результате total=0.

from/to обязательны только там, где они перечислены ниже; на остальных отчётах
они запрещены как неизвестные параметры. Timestamp UTC Z, from<to, полуоткрытый
интервал [from,to). Нет неявного «текущего месяца», скрытого диапазона или TZ клиента.
Отчёты выполняются live SQL из одного snapshot для items/count. Каждый запрос
видит committed данные своего snapshot; изменения после него попадут в следующий
запрос. API не обещает неизменный snapshot между разными страницами.

| Имя / схема строки | Параметры помимо limit/offset/sort | Строка, метрика и SQL | sort (первый — default) |
|---|---|---|---|
| active-rentals / ActiveRentalRow | region_id, user_id | Одна незакрытая аренда active VPS, JOIN user/region; id=rental_id. Включает просроченные до terminate | ends_at, -ends_at, id, -id |
| utilization / UtilizationRow | region_id, enabled | Один узел, включая пустой через LEFT JOIN. id=node_id; все total/used по CPU/RAM/disk, percent=100*used/total, округление 2 знака | id, -id, cpu_percent, -cpu_percent |
| revenue / RevenueRow | from, to, region_id, min_sales (>=0, default 0) | Одна пара UTC month/region_id. CTE, SUM(invoice.total_minor), COUNT(invoice); HAVING count>=min_sales | month, -month, revenue_minor, -revenue_minor |
| popular-plans / PopularPlanRow | from, to, region_id | Один использованный тариф, id=plan_id. COUNT первых rentals по starts_at; RANK по убыванию количества | rank, -rank, rental_count, -rental_count, id, -id |
| inactive-users / InactiveUserRow | disabled | Один user без status=active VPS (NOT EXISTS), включая никогда не арендовавших. id=user_id | id, -id, created_at, -created_at |
| expiring-rentals / ExpiringRentalRow | from, to, region_id, user_id | Одна active незакрытая аренда с ends_at в [from,to); id=rental_id | ends_at, -ends_at, id, -id |
| user-spend / UserSpendRow | from, to, user_id | Один user со счетами в периоде; CTE SUM/COUNT, cumulative через SUM OVER | -spend_minor, spend_minor, id, -id |
| price-history / PriceHistoryRow | from, to, plan_id | Одна цена с valid_from в [from,to), id=price_id; LAG по всей истории тарифа до фильтра дат | valid_from, -valid_from, id, -id |

Точные фильтры сочетаются через AND; отсутствие ID в фильтре даёт пустой результат.
Все равные ключи сортировки разрешаются id ASC; revenue — month ASC, region_id ASC.
RANK сохраняет одинаковый ранг и пропуски на равных значениях; вторичный ID влияет
только на выдачу, не на вычисление ранга. NULLS LAST для обоих направлений.

Доход и расходы считаются по **v_invoices.total_minor на дату списания v_invoices.created_at**.
Пополнения исключаются. Сумма учитывается целиком в момент оплаты. Каждый invoice
создаётся вместе со списанием, поэтому отдельный status=paid не нужен. Счета rent
и extend включаются одинаково, завершение VPS не убирает ранее полученный доход.
Регион берётся по rental → instance → node; изменение региона узла запрещено R2,
поэтому история не переезжает. Месяц — UTC первое число (`date` YYYY-MM-01).
При неполном месяце revenue включает только счета внутри заданного периода.
Пустые группы/пользователи без счетов в revenue/user-spend не синтезируются.
`min_sales` revenue считает счета, включая продления, не первые аренды.

Popular-plans, напротив, считает созданные аренды по starts_at; продление той же
аренды не увеличивает популярность, последующее завершение не вычитает её.
Фильтр региона применяется до ранжирования. User-spend возвращает spend_minor,
invoice_count и cumulative_spend_minor: SUM(spend_minor) OVER (ORDER BY spend_minor
DESC,user_id ASC ROWS UNBOUNDED PRECEDING), после user_id-фильтра и до LIMIT.
Выбор другой сортировки не меняет уже вычисленные cumulative значения.
Агрегаты вычисляются PostgreSQL numeric и проверяются на int64; превышение диапазона
любого денежного выходного поля — 409 amount_overflow, без усечения/строк/float.

Price-history: LAG(daily_price_minor) PARTITION BY plan_id ORDER BY valid_from,id
по всей истории, затем отбор valid_from. previous_daily_price_minor/change_minor
NULL для первой цены; иначе change=current-previous. Это история начала цен,
а не выбор всех интервалов, пересекающих период. Деактивированные тарифы включены.
Активность определяется по `instances.terminated_at IS NULL`. До expire истёкший VPS занимает
ресурсы и присутствует в active-rentals/utilization. Expiring допускает прошлый from.

## VIEW / MATERIALIZED VIEW и свежесть

Обязательные VIEW: `v_active_rentals` и `v_node_utilization` с теми же определениями,
что первые два отчёта. Обязательная `mv_monthly_revenue` — все оплаченные счета,
группа `(month,region_id)`, `invoice_count bigint`, `revenue_minor numeric` (SUM bigint).
MV хранит полные UTC месяцы без фильтров/пагинации, пары без счетов отсутствуют.
Публичная проекция проверяет денежный int64. Поля и типы MV — предложение DB,
не новая бизнес-таблица. При необходимости CONCURRENTLY позднее нужен unique index
на ключ пары; этот проект не требует CONCURRENTLY.

Месячная MV **не** используется для HTTP revenue с произвольными датами:
иначе частичный месяц был бы неверным, а refresh менял бы незаметно свежесть отчёта.
HTTP revenue читает `v_invoices`. MV используется для отдельной SQL-демонстрации
материализации/refresh и полного месячного среза. Ни восемь отчётов, ни каталог не
возвращают «кэшированные» значения из этой MV.

Предлагаемый endpoint `POST /api/v1/admin/maintenance/revenue/refresh`, без тела,
синхронно вызывает в транзакции:

```sql
public.refresh_monthly_revenue(p_actor_id bigint)
RETURNS TABLE (result jsonb)
```

Функция проверяет active admin, берёт transaction-level advisory lock с фиксированным
зарезервированным ключом `(7307,1)` через pg_try_advisory_xact_lock; false → custom
SQLSTATE P1013 → HTTP 409 refresh_in_progress. После lock выполняется обычный
REFRESH MATERIALIZED VIEW public.mv_monthly_revenue. Refresh и запись метаданных
атомарны, ответ 200 только после COMMIT. На ошибке старые MV/metadata остаются.
40001/40P01 повторяются по общему протоколу. Не принимаются SQL или имя view от клиента.
Прямые refresh, обходящие эту функцию, для app/seed запрещены; seed вызывает тот же
механизм после загрузки под подходящей доверенной ролью и передаёт seed admin ID.
SECURITY DEFINER wrapper с фиксированным search_path позволяет app только EXECUTE,
не владение MV. Конкретные grants подтверждает DB.

`result = {view:"mv_monthly_revenue",source_snapshot_at,refreshed_at}`.
Для точности refresh-транзакция — REPEATABLE READ: до первого запроса получить snapshot;
source_snapshot_at=transaction_timestamp() — временная метка этой транзакции,
**не** watermark created_at и не обещание включить все commit до этой метки.
В терминах MVCC данные соответствуют snapshot, полученному первым запросом транзакции;
Go начинает транзакцию непосредственно перед вызовом, без других бизнес-запросов.
refreshed_at=clock_timestamp() после завершения REFRESH, UTC.

DB предлагается служебная singleton-запись `{view_name text PK, source_snapshot_at
 timestamptz, refreshed_at timestamptz}`. До первого refresh её нет; это означает
«не обновлена», не нулевой доход. Метаданные сохраняются вместе с MV, доступны для
SQL-демонстрации; response refresh содержит те же значения. Между refresh MV может
устаревать неограниченно, автоматического SLA нет. Явный refresh обязателен после
seed и доступен по admin-команде; нового фонового сервиса не требуется.

## Контрольные примеры и приёмка реализации

Сохраняются исходные примеры из [testing.md](testing.md): invoices 1000+2000 →
revenue=3000; total CPU 8, used 2 → cpu_percent=25; один пользователь с двумя
счетами 1000+2000 → spend_minor=3000. Пополнение кошелька не меняет ни одну сумму.
Фикстуры синтетические и целиком внутри [from,to). Проверить дополнительно:
счёт точно в from включён, точно в to исключён; неполный месяц; пустой узел;
одинаковые ранги/сортировки; user без VPS; просроченный active; LAG с предыдущей
ценой до from; cumulative до pagination. Для MV проверить старый срез до refresh,
новый после, согласованные metadata и rollback, конкурентный refresh 409.
Это требования к будущим DB/Backend тестам, не заявление об их прохождении.
