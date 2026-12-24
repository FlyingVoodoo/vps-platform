# Эксплуатация

[Запуск Compose и роли](db-run.md) · [Ansible](../infrastructure/ansible/README.md)

CI запускает gofmt, go test, go vet, проверку Compose, затем миграции, smoke, Go integration с race detector и SQL-тесты. Логи и результаты сохраняются как artifacts.

## Мониторинг

Профиль monitoring включает Prometheus, Grafana и postgres-exporter. API отдаёт RPS, ошибки, задержки, активные запросы и Go runtime; PostgreSQL — доступность, подключения, commits и rollbacks. Exporter использует отдельный логин с pg_monitor.

На локальном тестовом стенде с включённым мониторингом:

```sh
docker compose stop db
curl -i http://localhost:8080/healthz
curl -i http://localhost:8080/readyz
docker compose start db
curl -i http://localhost:8080/readyz
```

Healthz остаётся 200, readiness при недоступной БД — 503. После восстановления дождитесь readiness 200. На графиках ошибки могут сохраняться в пределах окна агрегации. Не останавливать БД на общем стенде без согласования.

Секреты вне Git, порты только на loopback. Удалённый доступ через SSH-туннель. Нет HA, алертинга и автоматического rollback.
