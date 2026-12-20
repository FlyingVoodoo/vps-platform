# Модель аренды VPS

[Поля и типы](database.md) · [Транзакции и SQLSTATE](transactions.md) · [Отчёты](analytics.md)

## Сущности и ключи

Диаграмма показывает бизнес-связи и ключи. Кружок означает необязательное участие.
Для каждой новой учётной записи, машины и узла парную строку создаём в той же
транзакции. PK или UNIQUE на внешнем ключе ограничивает число таких строк одной.
Сам по себе внешний ключ не гарантирует наличие дочерней строки.

```mermaid
erDiagram
    users ||--|| wallets : "имеет"
    users ||--o{ instances : "владеет"
    wallets ||--o{ wallet_transactions : "проводки"
    regions ||--o{ compute_nodes : "содержит"
    compute_nodes ||--|| node_resources : "ёмкость"
    compute_nodes ||--o{ instances : "размещает"
    plans ||--o{ instances : "конфигурация"
    plans ||--o{ plan_prices : "история"
    instances ||--|| rentals : "аренда"
    instances ||--|{ instance_events : "события"
    rentals ||--|{ invoices : "оплаченные периоды"
    plan_prices ||--o{ invoices : "цена продажи"
    invoices |o--|| wallet_transactions : "списание"
    users {
        bigint id PK
        text email UK
    }
    wallets {
        bigint user_id PK, FK
        bigint balance_minor
    }
    wallet_transactions {
        bigint id PK
        bigint user_id FK
        bigint invoice_id FK, UK "NULL для пополнения"
        uuid request_id UK
        bigint amount_minor
        timestamptz created_at
    }
    regions {
        bigint id PK
        text code UK
    }
    compute_nodes {
        bigint id PK
        bigint region_id FK
        text name UK
    }
    node_resources {
        bigint node_id PK, FK
        int total_cpu
        int used_cpu
        int total_ram
        int used_ram
        int total_disk
        int used_disk
    }
    plans {
        bigint id PK
        text code UK
    }
    plan_prices {
        bigint id PK
        bigint plan_id FK
        bigint daily_price_minor
        timestamptz valid_from
        timestamptz valid_to
    }
    instances {
        bigint id PK
        bigint user_id FK
        bigint node_id FK
        bigint plan_id FK
        timestamptz created_at
        timestamptz terminated_at
    }
    instance_events {
        bigint id PK
        bigint instance_id FK
        text kind
    }
    rentals {
        bigint id PK
        bigint instance_id FK, UK
        timestamptz ends_at
    }
    invoices {
        bigint id PK
        bigint rental_id FK
        bigint plan_price_id FK
        uuid request_id UK
        timestamptz period_start
        int days
    }
```

У пополнения нет счёта. У каждого списания один счёт, а у счёта ровно одно
списание в завершённой операции. Уникальность invoice_id запрещает второе
списание. Перед фиксацией транзакции отложенный триггер `invoice_charge` проверяет
наличие списания, владельца кошелька, UUID, тариф, срок действия цены и сумму.
Завершение аренды сохраняет все счета.

Вне диаграммы находятся журнал изменений `audit_log`, ключи повторов запросов
и метаданные обновления материализованного представления. В журнале пара
`(entity, entity_id)` указывает на изменённый объект. FK здесь помешал бы
сохранить историю после удаления будущей цены.

## Функциональные зависимости и 3НФ

Каждый ключ слева определяет остальные атрибуты строки. В колонке примеров
показаны основные зависимости. Обозначение «или» разделяет альтернативные ключи.

| Отношение | Ключи | Примеры зависимых атрибутов |
|---|---|---|
| users | id или email | роль, хеш, дата создания, дата отключения, отображаемое имя после 002 |
| wallets | user_id | баланс |
| regions | id или code | название, доступность |
| compute_nodes | id или name | регион, доступность |
| node_resources | node_id | полные и занятые CPU, RAM, диск |
| plans | id или code | CPU, RAM, диск, доступность |
| plan_prices | id или (plan_id, valid_from) | ставка, конец интервала |
| instances | id | владелец, узел, тариф, имя, время создания и завершения |
| rentals | id или instance_id | начало, оплаченный конец, фактическое закрытие |
| invoices | id или request_id | аренда, версия цены, начало периода, число суток |
| wallet_transactions | id или request_id | кошелёк, сумма со знаком, ссылка на счёт, время |
| instance_events | id | VPS, вид события, время, детали |

Для каждой нетривиальной функциональной зависимости `X → A` в 3НФ либо
`X` определяет всю строку, либо `A` входит хотя бы в один потенциальный ключ.
При указанных бизнес-правилах все 12 таблиц удовлетворяют этому условию.

- У одного тарифа два интервала с одинаковым началом пересеклись бы.
  Поэтому `EXCLUDE` вместе с проверкой границ делает `(plan_id, valid_from)`
  ключом. Для определения ставки нужны и тариф, и начало действия цены.
- Регион определяется узлом. В `instances` достаточно `node_id`.
  Состояние VPS берётся из `terminated_at` в `v_instances`. Пока дата
  завершения не задана, VPS активен, даже если оплаченный срок уже истёк.
- В `invoices` хранятся только `id`, `request_id`, `rental_id`, `plan_price_id`,
  `period_start` и `days`. В `v_invoices` ставка берётся по `plan_price_id`
  из неизменяемой версии цены. Сумма равна ставке за сутки, умноженной
  на `days`. Конец периода равен `period_start + days * interval '24 hours'`.
  Время покупки берётся из связанного списания. При продлении покупка
  может произойти раньше начала нового периода.
- В `wallet_transactions` сумма положительна для пополнения и отрицательна
  для списания. Поле `kind` вычисляет `v_wallet_transactions`. Уникальный
  `invoice_id` определяет проводку только среди списаний. У пополнений
  он равен `NULL` и ключом всей таблицы служить не может.

Баланс кошелька и занятые ресурсы узла хранятся для атомарного списания
и резервирования. В своих таблицах они зависят от ключа `user_id` или
`node_id`. Баланс сверяют с суммой проводок, загрузку узла — с ресурсами
активных VPS. Такая сверка не создаёт зависимости между неключевыми полями
одной строки.

## Сверка с Backend по #7

Backend и DB согласовали в #7 имена, типы, порядок параметров,
ключи JSON, SQLSTATE и порядок блокировок. Статус зафиксирован в [contract-review.md](contract-review.md).
Имена параметров для именованных вызовов даны в [transactions.md](transactions.md).

| Функция в public | Типы аргументов | Результат одной строки |
|---|---|---|
| rent_instance | bigint, uuid, bigint, bigint, text, integer | result jsonb (RentalResult), replayed boolean |
| extend_rental | bigint, uuid, bigint, integer | result jsonb (RentalResult), replayed boolean |
| terminate_instance | bigint, bigint | result jsonb (Instance), replayed boolean |
| topup_wallet | bigint, uuid, bigint, bigint | result jsonb (TopupResult), replayed boolean |
| expire_rentals | bigint, integer DEFAULT 20 | result jsonb (ExpireResult) |
| refresh_monthly_revenue | bigint | result jsonb (RefreshResult) |

Go передаёт actor из проверенного JWT, открывает транзакцию и возвращает ответ
после COMMIT. При создании пользователя или узла он сразу добавляет кошелёк
или ресурсы. При изменении цены сначала блокирует строку тарифа FOR UPDATE,
затем меняет соответствующую цену. При уменьшении ёмкости сначала блокирует
узел. Параметры тарифа после первой аренды и регион узла сохраняются.
Для времени используются UTC и периоды [начало, конец). Суммы хранятся в копейках.
