
# Развёртывание через Ansible

Playbook развёртывает VPS Platform на одном хосте Fedora
с использованием Docker Engine и Docker Compose.

## Требования

- Ansible на управляющей машине.
- Fedora на целевом хосте.
- SSH-доступ и права sudo.
- Коллекция community.docker.

Все команды выполняются из корня репозитория.

## Подготовка

```bash
ansible-galaxy collection install \
  -r infrastructure/ansible/requirements.yml

cp infrastructure/ansible/inventory.example.ini \
   infrastructure/ansible/inventory.ini

cp .env.example infrastructure/ansible/.env.deploy
chmod 600 infrastructure/ansible/.env.deploy
```

Указать адрес сервера и SSH-пользователя в inventory.ini.
Заполнить .env.deploy собственными паролями и JWT_SECRET.

Inventory и файл окружения исключены из Git.
При обновлении существующего стенда необходимо сохранять
действующие учётные данные PostgreSQL.

## Развёртывание и обновление

```bash
ansible-playbook \
  -i infrastructure/ansible/inventory.ini \
  infrastructure/ansible/deploy.yml -K
```

Playbook устанавливает Docker, копирует отслеживаемые Git файлы,
передаёт конфигурацию окружения и запускает приложение,
PostgreSQL и мониторинг.

При изменении файлов выполняется полное развёртывание.
При отсутствии изменений поддерживается запущенное состояние
сервисов без повторного запуска bootstrap и migrate.

## Проверка

На целевом хосте:

```bash
cd /opt/vps-platform
sudo docker compose --profile monitoring ps -a

curl -fsS http://127.0.0.1:8080/healthz
curl -fsS http://127.0.0.1:8080/readyz
```

Для доступа с управляющей машины используется SSH-туннель:

```bash
ssh -N \
  -L 18080:127.0.0.1:8080 \
  -L 13000:127.0.0.1:3000 \
  -L 19090:127.0.0.1:9090 \
  user@host
```

Локальные адреса:

- API: http://localhost:18080
- Grafana: http://localhost:13000
- Prometheus: http://localhost:19090

## Результаты проверки

Стенд: Fedora 43, SELinux Enforcing, Docker Compose 5.6.0.

| Проверка | Результат |
|---|---|
| Первичное развёртывание | Успешно |
| Повторный запуск без изменений | changed=0, failed=0 |
| Восстановление остановленного API | changed=1, failed=0 |
| Сохранность тестовой записи PostgreSQL | Запись сохранена |
| Health и readiness | HTTP 200 |
| Prometheus | Все три scrape target доступны |
| Docker Compose config | Успешно |
| Go test и Go vet | Успешно |

PostgreSQL хранит данные в именованном volume pgdata.
Не использовать docker compose down -v при обновлении стенда.

## Ограничения

- Развёртывание рассчитано на один хост.
- Отсутствуют автоматический rollback и высокая доступность.
- Восстановление после частично выполненного обновления
  может потребовать ручного вмешательства.
- Пофайловое копирование увеличивает время выполнения playbook.
- Удалённые из Git файлы автоматически не удаляются с хоста.
- На тестовом хосте наблюдались предупреждения Ansible
  о дополнительных данных после JSON-ответа модуля.
  Выполнению проверенных задач они не препятствовали.
