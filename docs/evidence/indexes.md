# Сравнение индексов

| Запрос | Этап | Медиана, мс | Shared hit | Read | Dirtied | Все замеры, мс |
|---|---|---:|---:|---:|---:|---|
| Истечение | До | 21.376 | 1272 | 0 | 0 | 20.983, 20.734, 21.376, 22.056, 23.632 |
| Истечение | После | 0.813 | 533 | 0 | 0 | 0.813, 0.808, 0.909, 0.781, 0.998 |
| Доход | До | 32.55 | 4013 | 0 | 0 | 33.296, 31.021, 32.55, 32.6, 32.509 |
| Доход | После | 5.711 | 3258 | 0 | 0 | 6.523, 5.524, 5.699, 6.456, 5.711 |
| История | До | 14.122 | 1220 | 0 | 0 | 12.732, 13.234, 14.934, 14.122, 16.731 |
| История | После | 0.139 | 84 | 0 | 0 | 0.143, 0.139, 0.135, 0.136, 0.159 |
| INSERT | До | 103.416 | 4023 | 0 | 13 | 112.864, 103.416, 176.129, 95.597, 96.632 |
| INSERT | После | 95.365 | 7041 | 0 | 22 | 89.741, 95.365, 90.864, 101.236, 107.079 |
| UPDATE | До | 18.287 | 15735 | 0 | 8 | 17.673, 18.287, 17.844, 20.044, 20.733 |
| UPDATE | После | 29.161 | 17493 | 0 | 7 | 23.814, 30.241, 29.161, 28.479, 31.508 |

## Размеры в байтах

- rentals_open_end_idx — 1064960
- wallet_charge_time_idx — 3178496
- instances_user_history_idx — 4513792

## Деревья медианных планов

```text
Истечение, До
Sort rows=76 loops=1
  Nested Loop rows=76 loops=1
    Nested Loop rows=76 loops=1
      Nested Loop rows=76 loops=1
        Seq Scan rentals ((closed_at IS NULL) AND (ends_at >= '2026-03-01 00:00:00+00'::timestamp with time zone) AND (ends_at < '2026-03-02 00:00:00+00'::timestamp with time zone)) rows=76 loops=1
        Index Scan instances instances_pkey (id = r.instance_id) (terminated_at IS NULL) rows=1 loops=76
      Materialize rows=4 loops=76
        Nested Loop rows=4 loops=1
          Seq Scan regions rows=1 loops=1
          Seq Scan compute_nodes rows=4 loops=1
    Index Scan users users_pkey (id = i.user_id) rows=1 loops=76

Истечение, После
Sort rows=76 loops=1
  Nested Loop rows=76 loops=1
    Nested Loop rows=76 loops=1
      Nested Loop rows=76 loops=1
        Bitmap Heap Scan rentals rows=76 loops=1
          Bitmap Index Scan rentals_open_end_idx ((ends_at >= '2026-03-01 00:00:00+00'::timestamp with time zone) AND (ends_at < '2026-03-02 00:00:00+00'::timestamp with time zone)) rows=76 loops=1
        Index Scan instances instances_pkey (id = r.instance_id) (terminated_at IS NULL) rows=1 loops=76
      Materialize rows=4 loops=76
        Nested Loop rows=4 loops=1
          Seq Scan regions rows=1 loops=1
          Seq Scan compute_nodes rows=4 loops=1
    Index Scan users users_pkey (id = i.user_id) rows=1 loops=76

Доход, До
Aggregate (count(*) >= 1) rows=1 loops=1
  Sort rows=330 loops=1
    Nested Loop rows=330 loops=1
      Nested Loop rows=330 loops=1
        Nested Loop rows=330 loops=1
          Nested Loop rows=330 loops=1
            Seq Scan plan_prices rows=1 loops=1
            Nested Loop rows=330 loops=1
              Seq Scan wallet_transactions ((created_at >= '2026-03-01 00:00:00+00'::timestamp with time zone) AND (created_at < '2026-03-02 00:00:00+00'::timestamp with time zone)) rows=330 loops=1
              Index Scan invoices invoices_pkey (id = t.invoice_id) rows=1 loops=330
          Index Scan rentals rentals_pkey (id = b.rental_id) rows=1 loops=330
        Index Scan instances instances_pkey (id = r.instance_id) rows=1 loops=330
      Materialize rows=2 loops=330
        Seq Scan compute_nodes rows=4 loops=1

Доход, После
Aggregate (count(*) >= 1) rows=1 loops=1
  Sort rows=330 loops=1
    Nested Loop rows=330 loops=1
      Nested Loop rows=330 loops=1
        Nested Loop rows=330 loops=1
          Nested Loop rows=330 loops=1
            Seq Scan plan_prices rows=1 loops=1
            Nested Loop rows=330 loops=1
              Bitmap Heap Scan wallet_transactions rows=330 loops=1
                Bitmap Index Scan wallet_charge_time_idx ((created_at >= '2026-03-01 00:00:00+00'::timestamp with time zone) AND (created_at < '2026-03-02 00:00:00+00'::timestamp with time zone)) rows=330 loops=1
              Index Scan invoices invoices_pkey (id = t.invoice_id) rows=1 loops=330
          Index Scan rentals rentals_pkey (id = b.rental_id) rows=1 loops=330
        Index Scan instances instances_pkey (id = r.instance_id) rows=1 loops=330
      Materialize rows=2 loops=330
        Seq Scan compute_nodes rows=4 loops=1

История, До
Limit rows=20 loops=1
  Nested Loop rows=20 loops=1
    Nested Loop rows=20 loops=1
      Gather Merge rows=20 loops=1
        Sort rows=28 loops=2
          Seq Scan instances (user_id = 42) rows=52 loops=2
      Materialize rows=1 loops=20
        Seq Scan compute_nodes rows=1 loops=1
    Index Scan rentals rentals_instance_id_key (instance_id = instances.id) rows=1 loops=20

История, После
Limit rows=20 loops=1
  Nested Loop rows=20 loops=1
    Nested Loop rows=20 loops=1
      Index Scan instances instances_user_history_idx (user_id = 42) rows=20 loops=1
      Materialize rows=1 loops=20
        Seq Scan compute_nodes rows=1 loops=1
    Index Scan rentals rentals_instance_id_key (instance_id = instances.id) rows=1 loops=20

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
