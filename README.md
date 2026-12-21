# Trip Service

Сервис ведёт поездки и сохраняет координаты. HTTP, gRPC и Kafka используют общие сценарии приложения.

## Архитектура

```text
HTTP / gRPC ──────────┐
Kafka consumer ───────┴─→ usecase → домен и репозитории PostgreSQL
                              └─ после завершения поездки → Kafka producer
```

OpenAPI и protobuf генерируются в `internal/generated`, поскольку оба набора типов используются только внутри сервиса. Контракты HTTP и gRPC находятся в `contracts/openapi` и `contracts/proto`. Преобразования запросов и ответов живут в адаптерах. PostgreSQL, Kafka, OpenTelemetry и Push Service подключаются в `internal/container`. Сканер координат и его пул воркеров находятся в `internal/worker/positions`.

## Запуск

```bash
tripgoctl cluster start
tripgoctl environment start
tripgoctl connect
make migrate
make run
```

Переменные окружения описаны в `.env.example`. Команда `tripgoctl connect` подставляет адреса PostgreSQL, Push Service и брокера в `.env` и показывает URL Redpanda Console. Для запуска нужны Go 1.27.1 и `tripgoctl`, для линтинга — `golangci-lint`. Для генерации контрактов требуется `protoc` (на macOS — `brew install protobuf`). Go-плагины закреплены в `go.mod` и собираются командой `make generate`.

## Проверка

```bash
make generate
make lint
make test
make test-integration
```

Тесты запускаются с race detector. Моки для unit-тестов gRPC-хендлеров, Kafka-адаптера и подписок генерируются GoMock. Компонентный тест Push проверяет реальный gRPC-вызов к серверу в том же процессе. Интеграционные тесты используют PostgreSQL и Redpanda из окружения после `make migrate`. Kafka-тест проверяет создание поездки, повтор, конфликт для занятого водителя, отправку битого сообщения в DLQ и коммит последующей команды из той же партиции.

## gRPC

Сервер слушает `GRPC_ADDR` (по умолчанию в `.env.example` — `:9091`). Доступны reflection и `grpc.health.v1.Health/Check`. Полное имя сервиса — `tripgo.trip.v1.TripService`.

| Метод | Действие |
|---|---|
| `CreateTrip` | Создать поездку с необязательным `idempotency_key` |
| `GetTrip` | Получить поездку по UUID |
| `FinishTrip` | Завершить поездку и опубликовать событие |
| `AddPosition` | Сохранить координату поездки |
| `ListPositions` | Получить координаты с опциональными границами времени и лимитом |
| `WatchTripPositions` | Получать новые координаты, сохранённые через HTTP или gRPC |

`WatchTripPositions` передаёт новые точки нескольким подписчикам. У каждого буфер на 32 точки. При переполнении медленный клиент получает `RESOURCE_EXHAUSTED`. Поток закрывается после завершения поездки, отмены клиентом или остановки сервиса.

| Ошибка | gRPC | HTTP |
|---|---|---|
| Валидация | `INVALID_ARGUMENT` | 400 |
| `ErrTripNotFound` | `NOT_FOUND` | 404 |
| `ErrTripCompleted` | `FAILED_PRECONDITION` | 409 |
| `ErrDriverBusy` | `ALREADY_EXISTS` | 409 |
| Остальные ошибки gRPC | `INTERNAL` | 500 для непредвиденных ошибок HTTP |

```bash
grpcurl -plaintext localhost:9091 list
grpcurl -plaintext -d "{\"trip_id\":\"$TRIP_ID\"}" localhost:9091 tripgo.trip.v1.TripService/GetTrip
```

## Kafka

Таймаут операций с брокером задаёт `BROKER_REQUEST_TIMEOUT`, бюджет обработки одной команды — `TRIP_COMMAND_TIMEOUT`. Формат сообщений и примеры JSON описаны в [контрактах событий](contracts/events/README.md).

| Топик | Назначение | Ключ | Заголовки |
|---|---|---|---|
| `trip.events.v1` | Исходящий `TripCompletedEvent` | `trip_id` | `event_type=trip.completed`, `event_id`, `content-type=application/json` |
| `trip.commands.v1` | Входящий `CreateTripCommand` | `driver_id` | `content-type=application/json`, опционально `traceparent` |
| `trip.commands.v1.dlq` | Необработанная команда | исходный ключ | исходные заголовки и `dlq.reason`, `dlq.error`, `dlq.original_topic`, `dlq.original_partition`, `dlq.original_offset`, `dlq.occurred_at` |

Ключ `driver_id` сохраняет порядок команд одного водителя в партиции. Ключ `trip_id` группирует события одной поездки. Для ручной проверки в Redpanda Console отправьте валидную команду, повторите её с тем же `command_id` и отправьте битый JSON. Для нового запуска проверки возьмите новые идентификаторы команды и водителя.

**Обработка входящих сообщений.** Группа `trip-service` обрабатывает до четырёх партиций параллельно, каждую по порядку. Пока пачка партиции обрабатывается, её чтение приостановлено. Consumer продолжает читать остальные партиции и коммитит готовый оффсет отдельно для каждой. Для валидной команды транзакция берёт advisory lock по `command_id`, проверяет `processed_commands`, создаёт поездку с историей статуса и записывает идентификатор команды. Повторный `command_id` даёт `duplicate`. Новый `command_id` для занятого водителя даёт `driver_busy` и попадёт в DLQ.

```text
команда → JSON и обязательные поля → транзакция → ok / duplicate → коммит оффсета
                  │                     │
                  └─ ошибка ────────────┴─→ исходная запись в DLQ → коммит оффсета
```

Ошибки обработки команд сразу ведут в DLQ. Если брокер не подтвердил запись в DLQ, consumer сохраняет оффсет и повторно читает незакоммиченную запись после восстановления связи. После падения между коммитом БД и коммитом оффсета Kafka доставит команду повторно, а запись в `processed_commands` предотвратит создание второй поездки.

**Окно потери события.** Событие публикуется после коммита завершения поездки. Если процесс остановится до публикации или брокер не примет событие, поездка останется завершённой, HTTP вернёт 200 при работающем процессе, а событие может отсутствовать в топике. Ошибка отправки видна в логе и `tripgo.events.published{result="error"}`.

Для проверки лага выполните `rpk group describe trip-service --brokers "$BROKER_BROKERS"`. Пример результата в Console доступен на [скриншоте DLQ](docs/images/lab4-dlq.jpg).

## Опрос устаревших поездок

```text
PostgreSQL → сканер → ограниченная очередь → worker pool → Push Service
```

Сканер раз в `POSITION_CHECK_INTERVAL` выбирает активные поездки, которые не присылали координаты дольше `POSITION_STALE_AFTER`. Выборка читается keyset-батчами по `POSITION_SCAN_BATCH_SIZE`, без `OFFSET`. Пул из `POSITION_WORKERS` обработчиков отправляет водителям `REQUEST_POSITION`. Размер очереди задаёт `POSITION_QUEUE_SIZE`, общий бюджет задачи — `PUSH_REQUEST_TIMEOUT`. Гейтвей вызывает `SendPush` по `PUSH_GRPC_ADDR` через одно gRPC-соединение на процесс. Коды `UNAVAILABLE`, `DEADLINE_EXCEEDED` и `RESOURCE_EXHAUSTED` различаются в логах и по атрибуту `rpc.grpc.status_code`.

Одна поездка не ставится в очередь повторно. При получении координаты ожидающая задача отменяется. Очередь приоритетная: первой обрабатывается поездка, которая молчит дольше всех. При заполнении более старая задача вытесняет самую свежую, иначе новая задача получает результат `dropped`. После первого `dropped` сканер прекращает текущий обход и начинает заново на следующем тике.

При остановке HTTP и gRPC завершают текущие запросы, затем останавливаются сканер и Kafka consumer. Воркеры дорабатывают очередь, consumer завершает текущие сообщения и коммитит обработанные оффсеты. После этого закрываются клиенты Push Service и Kafka, PostgreSQL и экспортёры телеметрии. Если очистка зависла, процесс завершится по общему `SHUTDOWN_TIMEOUT` с записью об исчерпанном бюджете.

## Observability

JSON-логи `slog` включают идентификаторы спанов. OpenTelemetry экспортирует HTTP, gRPC, Kafka и PostgreSQL spans и метрики по OTLP.

| Метрика | Атрибуты |
|---|---|
| `tripgo.trips.active` | Текущее число поездок в статусе `active` по данным PostgreSQL |
| `rpc.server.duration`, `rpc.client.duration` | `rpc.method`, `rpc.grpc.status_code` |
| `messaging.publish.duration` | `messaging.destination.name` |
| `tripgo.events.published` | `event_type`, `result=ok\|error` |
| `tripgo.commands.consumed` | `result=ok\|duplicate\|dlq` |
| `tripgo.consumer.lag` | Суммарный лаг группы в топике команд |

W3C TraceContext передаётся в gRPC metadata и Kafka headers. Для ручной проверки создайте и завершите поездку по gRPC, скопируйте заголовок `traceparent` из записи `trip.events.v1` в новую валидную команду. В Jaeger по этому trace ID отобразятся `FinishTrip → publish → consume → INSERT` в Postgres.

### Логи

![Структурные JSON-логи](docs/images/structured-logs.png)

### Трейс в Jaeger

![Трейс завершения поездки](docs/images/jaeger-trace.png)

### Метрики в Grafana

Созданные поездки:

![Метрика созданных поездок](docs/images/metrics-trips-created.png)

Завершённые поездки:

![Метрика завершённых поездок](docs/images/metrics-trips-completed.png)

HTTP-запросы:

![HTTP-метрики](docs/images/metrics-http.png)

Операции PostgreSQL:

![Метрики PostgreSQL](docs/images/metrics-database.png)

## Мутационное тестирование

Пакеты `internal/domain` и `internal/usecase` проверены с помощью Gremlins.

| Запуск | Killed | Lived | Not covered | Покрытие мутаций |
|---|---:|---:|---:|---:|
| До дополнительного теста | 17 | 0 | 5 | 77,27% |
| После дополнительного теста | 22 | 0 | 0 | 100% |

После добавления теста повторного идемпотентного запроса все найденные мутации уничтожаются тестами. Отчёты сохранены в `docs/mutation`.

## Устойчивость

Push Service, публикация событий и запись в DLQ используют общую политику повторов.

| Переменная | По умолчанию | Назначение |
|---|---|---|
| `PUSH_RETRY_MAX_ATTEMPTS` | `3` | Число попыток вместе с первой |
| `PUSH_BACKOFF_INITIAL` | `100ms` | Базовая задержка первого повтора |
| `PUSH_BACKOFF_MAX` | `2s` | Потолок задержки backoff |
| `PUSH_BACKOFF_MULTIPLIER` | `2.0` | Множитель экспоненты |
| `PUSH_BACKOFF_JITTER` | `0.2` | Случайное отклонение до 20% |
| `PUSH_RATE_LIMIT_RPS` | `10` | Скорость пополнения токенов |
| `PUSH_RATE_LIMIT_BURST` | `5` | Ёмкость общего бакета |

Первая попытка начинается сразу. Перед повтором задержка растёт как `initial × multiplier^n` от `n = 0`, учитывает jitter и ограничивается `max`. Для `RESOURCE_EXHAUSTED` с метаданными `retry-after` используется серверная задержка в секундах или HTTP-дата. У Push повторяются `DEADLINE_EXCEEDED`, `UNAVAILABLE`, `INTERNAL` и `RESOURCE_EXHAUSTED`. Ошибки валидации и другие постоянные ошибки завершают вызов сразу. Kafka повторяет таймауты и временные ошибки брокера. У каждой задачи общий бюджет `PUSH_REQUEST_TIMEOUT` или `BROKER_REQUEST_TIMEOUT`, включая все ожидания. У попыток Push сохраняется один `request_id`, у события Kafka один `event_id`. При потере подтверждения Kafka возможна повторная доставка события с тем же идентификатором.

Каждая попытка Push расходует токен из общего потокобезопасного бакета. При пустом бакете запрос сразу отклоняется, чтобы воркер мог взять следующую задачу. Решения видны в `tripgo.ratelimit.decisions{result="allowed|rejected"}`.

## Кеш поездок

Вариант B использует локальный кеш для HTTP и gRPC `GetTrip`. Выбран, чтобы убрать повторные чтения PostgreSQL при открытии экранов одной поездки.

| Переменная | По умолчанию | Назначение |
|---|---|---|
| `CACHE_SHARDS` | `16` | Число шардов с отдельными блокировками |
| `CACHE_TTL` | `30s` | Время жизни записи |
| `CACHE_MAX_ENTRIES` | `1024` | Общий лимит записей, распределённый по шардам |

Шард выбирается по хешу UUID и вытесняет записи по LRU. При одновременном промахе по одному UUID выполняется одно чтение БД. Один фоновый цикл удаляет просроченные записи. Запись инвалидируется после коммита создания, в том числе из Kafka, завершения и сохранения координаты. Инвалидация исключает повторное заполнение кеша результатом запроса, который уже выполнялся к этому моменту. Кеш принадлежит процессу, поэтому в других репликах возраст данных ограничен TTL.

Метрики кеша включают `tripgo.cache.requests{result="hit|miss"}`, `tripgo.cache.size` и `tripgo.cache.evictions{reason="expired|capacity|invalidated"}`.
