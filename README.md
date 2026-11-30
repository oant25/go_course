# Trip Service

Сервис TripGo создаёт и завершает поездки, сохраняет координаты, возвращает маршрут и запрашивает позицию у водителя, если давно не получал координат.

## Запуск

Нужны Go версии из `go.mod`, Docker, `tripgoctl` и `make`. Для `make lint` установите `golangci-lint` 2.15.0 в `PATH` либо передайте путь через `GOLANGCI_LINT`.

```bash
tripgoctl cluster start        # один раз на машину
tripgoctl environment start    # запускает PostgreSQL, телеметрию и Push Service
tripgoctl connect              # показывает адреса компонентов
```

Проверьте `.env`, созданный `tripgoctl`. Если в значении `OTEL_RESOURCE_ATTRIBUTES` отсутствует `service.version`, допишите `,service.version=dev`. Затем примените миграции и запустите сервис.

```bash
make migrate
make run
```

`curl -fsS localhost:8080/health` проверяет, что процесс отвечает. `curl -fsS localhost:8080/ready` дополнительно проверяет доступность БД. Для остановки учебного окружения используйте `tripgoctl environment stop`.

## Конфигурация

`make` читает `.env.example`, затем переопределяет значения из `.env`. При прямом запуске бинарника передайте эти переменные в окружение процесса. Значения по умолчанию хранятся в `.env.example`. Отсутствие обязательного значения, неверный формат или неположительный таймаут останавливают запуск. Адреса и учётные данные локальных сервисов поступают из `.env`.

| Переменные | Назначение |
|---|---|
| `HTTP_ADDR`, `HTTP_READ_TIMEOUT`, `HTTP_READ_HEADER_TIMEOUT`, `HTTP_WRITE_TIMEOUT`, `HTTP_IDLE_TIMEOUT` | Адрес сервера и таймауты HTTP в формате `time.Duration` |
| `HTTP_RESPONSE_BUFFER_BYTES` | Лимит буфера обычных HTTP-ответов в байтах. Маршрут отдаётся целиком |
| `DATABASE_URL`, `DATABASE_MAX_CONNS`, `DATABASE_MIN_CONNS`, `DATABASE_MAX_CONN_LIFETIME` | Строка подключения и настройки пула PostgreSQL |
| `DATABASE_CONNECT_TIMEOUT`, `DATABASE_QUERY_TIMEOUT` | Таймауты подключения и запросов к БД |
| `LOG_LEVEL`, `SHUTDOWN_TIMEOUT` | Уровень JSON-логов и общий бюджет остановки |
| `OTEL_SERVICE_NAME`, `OTEL_RESOURCE_ATTRIBUTES` | Имя сервиса и атрибуты ресурса. Нужны `service.namespace`, `deployment.environment` и `service.version` |
| `OTEL_EXPORTER_OTLP_ENDPOINT`, `OTEL_EXPORTER_OTLP_PROTOCOL` | URL коллектора из `.env` и протокол `grpc` или `http/protobuf` |
| `OTEL_TRACES_SAMPLER`, `OTEL_TRACES_SAMPLER_ARG` | Выбор сэмплера. Аргумент от 0 до 1 нужен только для `traceidratio` и `parentbased_traceidratio` |
| `OTEL_EXPORTER_OTLP_TIMEOUT`, `OTEL_METRIC_EXPORT_INTERVAL`, `OTEL_METRIC_EXPORT_TIMEOUT`, `OTEL_BSP_SCHEDULE_DELAY` | Таймауты и интервалы экспорта в миллисекундах |
| `OTEL_BSP_MAX_QUEUE_SIZE`, `OTEL_BSP_MAX_EXPORT_BATCH_SIZE`, `TELEMETRY_ERROR_LOG_INTERVAL` | Размер очереди и пакета экспорта спанов, интервал между предупреждениями об ошибках телеметрии |

Переменные `IDEMPOTENCY_TTL` и `IDEMPOTENCY_CLEANUP_INTERVAL` оставлены для совместимости с шаблоном курса. Сервис ЛР3 их не читает.

## Архитектура

`cmd/trip-service` загружает конфигурацию и запускает приложение. `internal/container` связывает зависимости. HTTP-обработчики из `internal/http` вызывают сценарии из `internal/usecase`. Домен в `internal/domain` проверяет правила поездки и координат. Репозиторий в `internal/repository` выполняет запросы PostgreSQL, цепочка транзакций управляется `internal/infra/postgres/transaction`. Интерфейсы находятся в `contract.go` пакета-потребителя. Вложенный вызов `TxManager.Do` возвращает ошибку, а откат отменённой операции выполняется с отдельным ограниченным контекстом.

Код HTTP генерируется в `internal/generated` из неизменённых контрактов курса. `make generate` обновляет OpenAPI-код и моки `gomock`. В ЛР3 Push Service вызывается по HTTP.

## Координаты и маршрут

- `POST /api/v1/trips/{tripId}/positions` принимает `coordinates` и `recorded_at`. Успешный ответ содержит сохранённую точку и статус `201`. Невалидное тело или время более чем на минуту в будущем дают `400`, отсутствующая поездка — `404`, завершённая — `409`.
- `GET /api/v1/trips/{tripId}/positions` возвращает точки по возрастанию `recorded_at`, затем `id`. Для поездки без точек ответ содержит `{"positions":[]}`. Пагинации нет, память на выдачу растёт с длиной маршрута.
- Репозиторий блокирует строку поездки, добавляет точку и обновляет `last_position_at` через `GREATEST` в одной транзакции. При поздней доставке старая точка попадает в маршрут, а более новое время сохраняется. После фиксации ожидающая задача опроса отменяется. `GET /api/v1/trips/{tripId}` и завершение поездки возвращают фактический `last_position_at`. До первой точки поле равно `null`.
- Ошибки API поездок возвращаются в `application/problem+json` со стабильным `code`. Служебные `/health` и `/ready` возвращают `HealthResponse` по контракту. В журнал ошибок БД попадают `SQLSTATE`, безопасное описание и шаблон SQL без значений параметров.

## Опрос устаревших поездок

`PostgreSQL → сканер по тикеру → ограниченная FIFO-очередь → воркеры → Push Service`

Сканер выполняет один параметризованный SQL-запрос на тик. Частичный индекс по `COALESCE(last_position_at, started_at), id` содержит только активные поездки. Запрос начинает с тех, кто дольше всех не присылал координаты. Обходы выполняются последовательно.

Поездка с ожидающей или выполняющейся задачей повторно в очередь не попадает. Если пришла координата, воркер пропускает отменённую задачу при чтении из канала. При заполненной очереди сканер увеличивает счётчик `dropped`, пишет `Warn` и сразу продолжает обход. Если поездка всё ещё без свежих координат, следующий обход снова увидит её в выборке.

Воркер делает один HTTP-вызов `REQUEST_POSITION` получателю `driver_id` без повторных попыток. Для каждой поездки между двумя началами HTTP-вызова проходит как минимум `POSITION_CHECK_INTERVAL`. Пока пауза не истекла, сканер учитывает поездку как `duplicate`. После паузы поездка может попасть в очередь на ближайшем тике. Отметки хранятся только в памяти и сбрасываются при перезапуске.

| Переменная | Значение в `.env.example` | Назначение |
|---|---|---|
| `POSITION_CHECK_INTERVAL` | `30s` | Период сканирования и минимальная пауза между вызовами для одной поездки |
| `POSITION_STALE_AFTER` | `60s` | Возраст последней точки или начала поездки, после которого нужен опрос |
| `POSITION_WORKERS` | `4` | Число воркеров |
| `POSITION_QUEUE_SIZE` | `100` | Ёмкость очереди |
| `PUSH_HTTP_URL` | из `.env` | Базовый HTTP-адрес Push Service |
| `PUSH_REQUEST_TIMEOUT` | `1s` | Таймаут вызова Push Service |

По `SIGINT` и `SIGTERM` сервис останавливает приём запросов и ждёт текущие. Затем останавливается сканер, очередь закрывается и воркеры дорабатывают принятые задачи. После них закрывается транспорт Push Service, завершается экспорт телеметрии и закрывается пул PostgreSQL. У всех этапов общий `SHUTDOWN_TIMEOUT`. При исчерпании бюджета сервис логирует принудительное завершение и выходит с кодом 1.

## Проверки

```bash
make test
make lint
```

`make test` запускает unit-тесты и интеграционные тесты с `-race -count=2`, печатает покрытие. `make test-unit` работает без PostgreSQL. Для `make test-integration` нужны доступный PostgreSQL из `DATABASE_URL` и разрешение создавать схемы. Тесты репозитория сами создают, мигрируют и удаляют отдельные схемы. HTTP-тесты гейтвея поднимают локальную заглушку через `httptest`.

При ручной проверке создайте поездку и дождитесь `REQUEST_POSITION` в `tripgoctl environment logs push-service`. При поступлении свежих координат новые задачи не ставятся. Для проверки переполнения установите `POSITION_QUEUE_SIZE=10`, создайте много устаревших активных поездок и проверьте рост `dropped`.

В Grafana доступны `tripgo.stale_checks`, `tripgo.position_requests.queue.size`, `tripgo.position_requests.workers.active`, `tripgo.position_requests`, `tripgo.position_requests.duration` и `tripgo.positions.saved`. В Jaeger спан воркера содержит ссылку на спан сканирования, а HTTP-вызов Push Service идёт дочерним спаном воркера. Снимок метрик под нагрузкой и вывод `EXPLAIN (ANALYZE)` приложите к MR.
