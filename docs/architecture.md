# Архитектура

Клиент или Swagger обращается к Go REST API (Chi, pgx). Один процесс, модули auth, catalog, rentals и reports. HTTP-слой проверяет входные данные и права, слой database управляет транзакциями и вызывает SQL. PostgreSQL хранит данные и обеспечивает инварианты.

Compose запускает db, bootstrap ролей, migrate (Goose) и api. Bootstrap и migrate — одноразовые контейнеры. API использует отдельный логин vps_app_login. Healthz проверяет HTTP-процесс, readyz — доступность БД. API и PostgreSQL публикуются только на loopback.

Опциональный профиль monitoring включает Prometheus, postgres-exporter и Grafana. Ansible развёртывает тот же Compose на одном Fedora-хосте. PostgreSQL один экземпляр, HA нет.

[Модель данных](db-model.md) · [Транзакции](transactions.md) · [Эксплуатация](infrastructure.md)
