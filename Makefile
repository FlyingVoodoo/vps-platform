.PHONY: test config up down
test:
	cd backend && go test ./... && go vet ./...
config:
	JWT_SECRET="$$(openssl rand -base64 32)" docker compose --env-file .env.example config --quiet
up:
	docker compose up --build -d
down:
	docker compose down
