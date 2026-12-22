# Сравнение индексов

| Запрос | Этап | Медиана, мс | Shared hit | Read | Dirtied | Все замеры, мс |
|---|---|---:|---:|---:|---:|---|
| Истечение | До | 18.736 | 814 | 0 | 0 | 18.617, 18.736, 20.881, 18.786, 18.395 |
| Истечение | После | 0.204 | 75 | 0 | 0 | 0.204, 0.155, 0.226, 0.839, 0.186 |
| Доход | До | 29.315 | 2032 | 0 | 0 | 36.359, 29.315, 28.14, 29.722, 27.412 |
| Доход | После | 3.367 | 1277 | 0 | 0 | 3.297, 4.103, 3.043, 3.705, 3.367 |
| История | До | 18.099 | 1112 | 0 | 0 | 18.099, 17.735, 18.008, 24.478, 19.158 |
| История | После | 0.043 | 23 | 0 | 0 | 0.043, 0.052, 0.043, 0.05, 0.042 |
| INSERT | До | 162.868 | 4025 | 0 | 14 | 181.849, 135.059, 162.868, 170.287, 97.381 |
| INSERT | После | 99.273 | 7038 | 0 | 20 | 95.896, 99.434, 101.662, 99.209, 99.273 |
| UPDATE | До | 19.043 | 15733 | 0 | 7 | 18.744, 18.186, 19.043, 20.573, 21.557 |
| UPDATE | После | 26.603 | 17497 | 0 | 18 | 22.047, 26.494, 28.608, 26.603, 28.674 |

## Размеры в байтах

- exp_probe — 1064960
- income_probe — 3178496
- history_probe — 4513792

## Деревья медианных планов

```text
Истечение, До
Sort rows=76 loops=1
  Seq Scan rentals ((closed_at IS NULL) AND (ends_at >= '2026-03-01 00:00:00+00'::timestamp with time zone) AND (ends_at < '2026-03-02 00:00:00+00'::timestamp with time zone)) rows=76 loops=1

Истечение, После
Sort rows=76 loops=1
  Bitmap Heap Scan rentals rows=76 loops=1
    Bitmap Index Scan exp_probe ((ends_at >= '2026-03-01 00:00:00+00'::timestamp with time zone) AND (ends_at < '2026-03-02 00:00:00+00'::timestamp with time zone)) rows=76 loops=1

Доход, До
Aggregate rows=1 loops=1
  Nested Loop rows=330 loops=1
    Seq Scan plan_prices rows=1 loops=1
    Nested Loop rows=330 loops=1
      Seq Scan wallet_transactions ((created_at >= '2026-03-01 00:00:00+00'::timestamp with time zone) AND (created_at < '2026-03-02 00:00:00+00'::timestamp with time zone)) rows=330 loops=1
      Index Scan invoices invoices_pkey (id = t.invoice_id) rows=1 loops=330

Доход, После
Aggregate rows=1 loops=1
  Nested Loop rows=330 loops=1
    Seq Scan plan_prices rows=1 loops=1
    Nested Loop rows=330 loops=1
      Bitmap Heap Scan wallet_transactions rows=330 loops=1
        Bitmap Index Scan income_probe ((created_at >= '2026-03-01 00:00:00+00'::timestamp with time zone) AND (created_at < '2026-03-02 00:00:00+00'::timestamp with time zone)) rows=330 loops=1
      Index Scan invoices invoices_pkey (id = t.invoice_id) rows=1 loops=330

История, До
Limit rows=20 loops=1
  Sort rows=20 loops=1
    Seq Scan instances (user_id = 42) rows=104 loops=1

История, После
Limit rows=20 loops=1
  Index Scan instances history_probe (user_id = 42) rows=20 loops=1

INSERT, До
ModifyTable instances rows=0 loops=1
  Function Scan rows=1000 loops=1

INSERT, После
ModifyTable instances rows=0 loops=1
  Function Scan rows=1000 loops=1

UPDATE, До
ModifyTable rentals rows=0 loops=1
  Index Scan rentals rentals_pkey ((id >= 1) AND (id <= 4000)) (closed_at IS NULL) rows=1000 loops=1

UPDATE, После
ModifyTable rentals rows=0 loops=1
  Index Scan rentals rentals_pkey ((id >= 1) AND (id <= 4000)) (closed_at IS NULL) rows=1000 loops=1
```
