// Package integration содержит интеграционные тесты StorageGateway.
// Тесты поднимают PostgreSQL в контейнере (testcontainers), применяют настоящие
// миграции из app/StorageGateway/migrations и проверяют репозиторий и сервис на живой БД.
// Нужен запущенный Docker; без него тесты пропускаются.
//
// Тесты помечены build-тегом integration и не входят в обычный прогон:
//
//	go test -tags=integration ./app/StorageGateway/pkg/integration/
package integration
