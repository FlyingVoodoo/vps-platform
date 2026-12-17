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
        bigint total_minor
    }
```

У пополнения нет счёта. У каждого списания один счёт, а у счёта ровно одно
списание в завершённой операции. Уникальность invoice_id запрещает второе
списание. Функции создают обе записи вместе. Завершение аренды не стирает счета.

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
| instances | id | владелец, узел, тариф, имя, состояние, время создания и завершения |
| rentals | id или instance_id | начало, оплаченный конец, фактическое закрытие |
| invoices | id или request_id | аренда, цена, период, дни, сумма, время продажи |
| wallet_transactions | id или request_id | кошелёк, сумма, вид, ссылка на счёт, время |
| instance_events | id | VPS, вид события, время, детали |

У одного тарифа два непустых интервала с одинаковым началом пересеклись бы.
Поэтому EXCLUDE делает пару (plan_id, valid_from) ключом. Уникальный nullable
invoice_id определяет проводку только среди списаний.

Основные факты разнесены по 3НФ. Например, регион определяется узлом, поэтому
в instances хранится только node_id. Ставка относится к версии цены, у тарифа
может быть несколько версий. Продление добавляет новый счёт к прежней аренде.
Реквизиты клиента не копируются в каждую проводку.

Есть осознанная избыточность. Баланс и загрузка узла кэшируют агрегаты других
отношений. Их меняют под блокировками вместе с проводками и статусом VPS и
сверяют с первичными записями. В счёте сохранены снимок ставки и производные
значения. Зависимости plan_price_id → daily_price_minor, (daily_price_minor, days)
→ total_minor и (period_start, days) → period_end выходят за строгую 3НФ.
Они нужны для воспроизводимости оплаченного документа. Согласованность проверяют
операция продажи, ограничения на сумму и период и запрет переписывать историю.

## Сверка с Backend по #7

Со стороны БД принимаем предложенные в #7 имена, типы, порядок параметров,
ключи JSON, SQLSTATE и порядок блокировок. Совместное ревью остаётся за командой.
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
