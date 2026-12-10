# Trip Service

TripGo создаёт, читает и завершает поездки, сохраняет координаты, возвращает маршрут и опрашивает водителя, если давно не получал координат. В ЛР4 HTTP и gRPC используют общие сценарии. Сервис публикует завершения в Kafka и создаёт поездки по входящим командам.

## Запуск

Нужны Go версии из [go.mod](go.mod), Docker, `tripgoctl` и `make`. Для кодогенерации установите `protoc`, например пакетом `protobuf`. Для проверок установите `golangci-lint` 2.15.0 в `PATH` или укажите его путь через `GOLANGCI_LINT`. В ручных примерах используются `grpcurl` и `jq`.

```bash
tripgoctl cluster start
tripgoctl environment start
tripgoctl connect
make migrate
make run
```

`environment.toml` поднимает PostgreSQL, телеметрию, Push Service, Redpanda и Console. Адреса компонентов и учётные данные локальной БД `tripgoctl` записывает в `.env`. Ссылки на Redpanda Console, Jaeger и Grafana берите из `tripgoctl connect`.

Проверяйте HTTP через `curl -fsS localhost:8080/health`. Ручка `/ready` дополнительно проверяет БД. gRPC слушает `:9091`, включает стандартный health check и reflection.

```bash
grpcurl -plaintext localhost:9091 list
grpcurl -plaintext -d '{"service":"tripgo.trip.v1.TripService"}' \
  localhost:9091 grpc.health.v1.Health/Check
```

Для остановки процесса используйте `Ctrl+C`, для остановки учебного окружения — `tripgoctl environment stop`.

## Конфигурация

`make` читает `.env.example`, затем переопределяет значения из `.env`. При прямом запуске бинарника передайте эти переменные в окружение процесса. Конфигурация проверяется при старте.

| Переменные | Назначение |
|---|---|
| `HTTP_ADDR`, `HTTP_READ_TIMEOUT`, `HTTP_READ_HEADER_TIMEOUT`, `HTTP_WRITE_TIMEOUT`, `HTTP_IDLE_TIMEOUT` | Адрес сервера и таймауты HTTP в формате `time.Duration` |
| `HTTP_RESPONSE_BUFFER_BYTES` | Размер буфера обычных HTTP-ответов в байтах |
| `GRPC_ADDR` | Адрес входящего gRPC-сервера, по умолчанию `:9091` |
| `DATABASE_URL`, `DATABASE_MAX_CONNS`, `DATABASE_MIN_CONNS`, `DATABASE_MAX_CONN_LIFETIME` | Строка подключения и настройки пула PostgreSQL |
| `DATABASE_CONNECT_TIMEOUT`, `DATABASE_QUERY_TIMEOUT` | Таймауты подключения и запросов к БД |
| `LOG_LEVEL`, `SHUTDOWN_TIMEOUT` | Уровень JSON-логов и общий бюджет остановки |
| `PUSH_GRPC_ADDR` | Адрес `host:port` заглушки Push Service из `.env` |
| `PUSH_REQUEST_TIMEOUT` | Таймаут одного gRPC-вызова Push Service, по умолчанию `1s` |
| `BROKER_BROKERS` | Kafka bootstrap-адреса `host:port` из `.env`, через запятую для нескольких брокеров |
| `BROKER_REQUEST_TIMEOUT` | Таймаут публикации, подключения к брокеру, коммита и запроса лага, по умолчанию `3s` |
| `TRIP_EVENTS_TOPIC`, `TRIP_COMMANDS_TOPIC`, `TRIP_COMMANDS_DLQ_TOPIC` | Топики событий, команд и DLQ |
| `CONSUMER_GROUP`, `CONSUMER_WORKERS` | Группа `trip-service` и предел параллельной обработки, по умолчанию `4` |
| `OTEL_SERVICE_NAME`, `OTEL_RESOURCE_ATTRIBUTES` | Имя сервиса, `service.namespace`, `deployment.environment` и необязательная версия `service.version`. Версия по умолчанию — `dev` |
| `OTEL_EXPORTER_OTLP_ENDPOINT`, `OTEL_EXPORTER_OTLP_PROTOCOL` | URL коллектора из `.env` и протокол `grpc` или `http/protobuf` |
| `OTEL_TRACES_SAMPLER`, `OTEL_TRACES_SAMPLER_ARG` | Сэмплер и доля трассировки для `traceidratio` и `parentbased_traceidratio` |
| `OTEL_EXPORTER_OTLP_TIMEOUT`, `OTEL_METRIC_EXPORT_INTERVAL`, `OTEL_METRIC_EXPORT_TIMEOUT`, `OTEL_BSP_SCHEDULE_DELAY` | Интервалы и таймауты экспорта в миллисекундах |
| `OTEL_BSP_MAX_QUEUE_SIZE`, `OTEL_BSP_MAX_EXPORT_BATCH_SIZE`, `TELEMETRY_ERROR_LOG_INTERVAL` | Пределы очереди спанов и интервал между предупреждениями об ошибках телеметрии |

В шаблоне сохранены `IDEMPOTENCY_TTL` и `IDEMPOTENCY_CLEANUP_INTERVAL` для совместимости с материалами курса. Идемпотентность команд Kafka обеспечивается ключом `command_id` в PostgreSQL.

## Архитектура

`cmd/trip-service` загружает конфигурацию. `internal/container` создаёт и передаёт зависимости. HTTP-обработчики в `internal/http` и gRPC-адаптеры в `internal/grpc/trip` используют одни экземпляры сценариев из `internal/usecase`. Домен проверяет правила поездки и координат. Репозиторий выполняет запросы PostgreSQL, границы транзакций задаёт `TxManager`. Контракты зависимостей объявляет пакет-потребитель.

`internal/consumer/tripcommands` разбирает команды, вызывает сценарий создания и формирует DLQ-записи. `internal/producer/tripevents` формирует событие завершения. Брокерный клиент, отчёты о лаге и передача контекста находятся в `internal/infra/kafka`. В конвейере опроса координат поменялся адаптер `internal/gateway/push`. Интерфейс `RequestPosition`, сценарий сохранения и пул воркеров используют прежнюю схему взаимодействия.

`make generate` обновляет OpenAPI-код, protobuf и моки `gomock`. `make generate-proto` собирает плагины `protoc` из версий инструментов в `go.mod`. Путь Go-пакета внешнего `push.proto` задаётся параметром генератора, исходная спецификация Push Service доступна в [контрактах курса](contracts/proto/push/v1/push.proto).

## HTTP и gRPC

| Метод gRPC | Эквивалент HTTP |
|---|---|
| `CreateTrip` | `POST /api/v1/trips` |
| `GetTrip` | `GET /api/v1/trips/{tripId}` |
| `FinishTrip` | `POST /api/v1/trips/{tripId}/finish` |
| `AddPosition` | `POST /api/v1/trips/{tripId}/positions` |
| `ListPositions` | `GET /api/v1/trips/{tripId}/positions` |

Сервис `tripgo.trip.v1.TripService` описан в [protobuf-контракте](contracts/proto/trip/v1/trip_service.proto). Время передаётся как `Timestamp`, статус — как enum, цена — как `int64` в целых рублях. `ListPositions` принимает ID поездки и возвращает весь маршрут по `recorded_at`, затем по `id`. Номера полей фильтрации из заготовки зарезервированы, оба транспорта возвращают маршрут целиком.

| Причина | gRPC | HTTP |
|---|---|---|
| Ошибка валидации | `INVALID_ARGUMENT` | `400 invalid_request` |
| Поездка отсутствует | `NOT_FOUND` | `404 trip_not_found` |
| Поездка завершена | `FAILED_PRECONDITION` | `409 trip_completed` |
| Водитель занят | `ALREADY_EXISTS` | `409 driver_busy` |
| Внутренний сбой | `INTERNAL` | `500 internal_error` |

Маппинг gRPC сосредоточен в `internal/grpc/grpcerror`, HTTP — в `internal/http/domainerror`. Оба транспорта логируют исход запроса и передают контекст трассировки.

## Координаты и опрос

Сохранение координаты блокирует строку поездки, добавляет точку и обновляет `last_position_at` через `GREATEST` в одной транзакции. Поздняя точка остаётся в маршруте, а время последней позиции сохраняет более новое значение. После фиксации ожидающая задача опроса отменяется. До первой точки `last_position_at` отсутствует в gRPC и равен `null` в HTTP.

Сканер использует частичный индекс по `COALESCE(last_position_at, started_at), id` и передаёт устаревшие поездки ограниченной очереди. Пока задача ждёт или выполняется, сканер учитывает `duplicate`. Переполнение даёт `dropped`, а отдельная паника запроса учитывается как ошибка со стеком в логе.

| Переменная | По умолчанию | Назначение |
|---|---|---|
| `POSITION_CHECK_INTERVAL` | `30s` | Период сканирования |
| `POSITION_STALE_AFTER` | `60s` | Возраст последней точки или начала поездки, после которого нужен опрос |
| `POSITION_WORKERS` | `4` | Число воркеров |
| `POSITION_QUEUE_SIZE` | `100` | Ёмкость FIFO-очереди |

Каждая задача вызывает `tripgo.push.v1.PushService/SendPush` с видом `REQUEST_POSITION`, водителем в `recipient_id` и поездкой в `data.trip_id`. Соединение gRPC переиспользуется. Учебная заглушка принимает plaintext HTTP/2. Коды `UNAVAILABLE`, `DEADLINE_EXCEEDED` и `RESOURCE_EXHAUSTED` различаются в логах воркера и в `rpc.client.duration`.

## Kafka и гарантии доставки

| Топик | Ключ | Содержимое и заголовки |
|---|---|---|
| `trip.events.v1` | `trip_id` | JSON `trip.completed`. Заголовки `event_type`, `event_id`, `content-type: application/json` |
| `trip.commands.v1` | `driver_id` | JSON команды создания поездки, `content-type: application/json`. Группа потребителя `trip-service` |
| `trip.commands.v1.dlq` | Исходный ключ | Исходное тело и заголовки, дополненные `dlq.reason`, `dlq.error`, `dlq.original_topic`, `dlq.original_partition`, `dlq.original_offset`, `dlq.occurred_at` |

Полные поля и примеры JSON описаны в [контракте событий](contracts/events/README.md). Топики создаёт окружение. Ключ `driver_id` направляет команды одного водителя в одну партицию. Ключ `trip_id` сохраняет порядок событий одной поездки. Партиции обрабатываются независимо, записи внутри партиции — последовательно.

1. Валидная команда регистрирует `command_id` в `processed_commands` и сохраняет поездку с историей в одной транзакции PostgreSQL. Связь между `processed_commands` и `trips` проверяется при фиксации транзакции. Повторный `command_id` даёт `duplicate` вместо второго создания. Новая команда с занятым водителем даёт ошибку обработки.
2. Битый JSON, ошибка валидации или отказ выполнения отправляются в DLQ без повторной попытки бизнес-операции в текущем сеансе. Тело сохраняется, причина и безопасное описание идут в заголовки. После подтверждения публикации в DLQ потребитель может продолжить работу с партицией.
3. Автокоммит выключен. Для каждой партиции вручную фиксируется последнее смещение, до которого все полученные записи обработаны: команда сохранена, распознана как дубль либо подтверждена публикация в DLQ. Если брокер не подтвердил DLQ или коммит, потребитель начинает новый сеанс с сохранённых оффсетов. Падение между фиксацией БД и коммитом оффсета даёт повторную доставку, которую отсеивает `processed_commands`. Для DLQ возможна повторная запись при сбое между подтверждением публикации и коммитом оффсета.

После фиксации завершения поездки сценарий передаёт событие продюсеру. Его UUID один раз создаётся для тела и заголовка. Публикация ограничена таймаутом и учитывается как `ok` или `error`. Если процесс остановится после фиксации, но до отправки, либо брокер откажет при публикации, поездка останется завершённой, а событие может потеряться. Запрос завершения всё равно возвращает успех, сбой виден в `Error` и `tripgo.events.published{result="error"}`. В ЛР4 публикация выполняется без транзакционного outbox.

По `SIGINT` и `SIGTERM` HTTP и gRPC прекращают приём запросов и завершают текущие, для gRPC вызывается `GracefulStop`. Затем консьюмер завершает уже начатую обработку и коммит, сканер останавливается, воркеры дорабатывают принятую очередь. После них закрываются клиент Push Service, телеметрия, брокерный клиент и пул PostgreSQL. `SHUTDOWN_TIMEOUT` задаёт общий дедлайн.

## Наблюдаемость

Grafana и Jaeger доступны по ссылкам из `tripgoctl connect`. Новые инструменты OpenTelemetry:

| Метрика | Метки |
|---|---|
| `rpc.server.duration`, `rpc.client.duration` | `rpc.method`, `rpc.grpc.status_code` |
| `messaging.publish.duration` | `messaging.destination.name` |
| `tripgo.events.published` | `event_type`, `result=ok/error` |
| `tripgo.commands.consumed` | `result=ok/duplicate/dlq` |
| `tripgo.consumer.lag` | Суммарное отставание группы по партициям топика команд |

Сканирование и очередь координат по-прежнему видны через `tripgo.stale_checks`, `tripgo.position_requests.queue.size` и `tripgo.position_requests.workers.active`. В Jaeger спан воркера связан со спаном сканера через span link, а gRPC-вызов Push Service вложен в спан воркера.

Лог запроса содержит `trace_id` и `span_id`. W3C TraceContext передаётся в метаданных gRPC и заголовках Kafka. Для ручной проверки откройте в Console событие `trip.completed` и скопируйте его `traceparent`. Опубликуйте отдельную валидную команду с новым `command_id` и свободным водителем, добавив скопированный заголовок. В Jaeger откройте Trace ID из `traceparent`. В дереве появятся спан публикации `publish`, продолжающий его `consume` и запросы PostgreSQL при создании поездки.

## Проверки

В окружении ЛР4 выполните:

```bash
make generate
make lint
make test
```

`make test-unit` запускает unit-тесты и печатает покрытие. `make test-integration` включает тесты PostgreSQL, gRPC-гейтвея и Kafka. Для интеграционных тестов нужны `DATABASE_URL` с правом создавать схемы и `BROKER_BROKERS` с доступом к брокеру. Обе группы запускаются с `-race -count=2`. В [интеграционном тесте Kafka](internal/repository/trip/kafka_integration_test.go) команда проходит через брокер до сохранения в БД.

### Ручная проверка API и событий

Создайте поездку через HTTP, прочитайте её по одному ID обоими транспортами, затем завершите:

```bash
BASE=http://localhost:8080
TRIP_ID=$(curl -fsS "$BASE/api/v1/trips" \
  -H 'Content-Type: application/json' --data @- <<JSON | jq -er '.id'
{
  "user_id": "$(uuidgen)",
  "driver_id": "$(uuidgen)",
  "start_point": {"latitude": 59.94, "longitude": 30.31},
  "end_point": {"latitude": 59.93, "longitude": 30.36},
  "price": 1450
}
JSON
)

curl -fsS "$BASE/api/v1/trips/$TRIP_ID"
grpcurl -plaintext -d "$(printf '{"trip_id":"%s"}' "$TRIP_ID")" \
  localhost:9091 tripgo.trip.v1.TripService/GetTrip
curl -fsS -X POST "$BASE/api/v1/trips/$TRIP_ID/finish"
```

В Console откройте `trip.events.v1` и найдите событие по `trip_id`. Проверьте ключ, совпадение `event_id` в теле и заголовке и времена в UTC.

1. В `trip.commands.v1` опубликуйте [валидный JSON команды](contracts/events/README.md) с новыми `command_id` и `driver_id`. В поле Key укажите `driver_id` и добавьте заголовок `content-type: application/json`. Сопоставьте `command_id` и `trip_id` через `processed_commands`.
2. Опубликуйте ту же команду с тем же `command_id`. Сохранится тот же `trip_id`, вырастет счётчик `duplicate`.
3. Опубликуйте текст `{`. В `trip.commands.v1.dlq` проверьте исходное тело и заголовки с причиной и оффсетом. Отправьте ещё одну валидную команду с новыми UUID в ту же партицию и подтвердите, что она обработалась. Снимок DLQ с телом и заголовками приложите к PR.

Команды `rpk` с адресом брокера печатает `tripgoctl connect`. Если `BROKER_BROKERS` уже задан в терминале, лаг группы и содержимое DLQ можно проверить так:

```bash
rpk group describe trip-service --brokers "$BROKER_BROKERS"
rpk topic consume trip.commands.v1.dlq --num 1 --brokers "$BROKER_BROKERS"
```

После обработки лаг группы должен уйти в ноль. Опрос координат можно проверить в логах заглушки через `tripgoctl environment logs push-service`.
