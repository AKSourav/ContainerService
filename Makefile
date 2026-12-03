BIN      := bin
DSN      ?= postgres://$(USER)@localhost:5432/ecs?sslmode=disable
TEST_DSN ?= postgres://$(USER)@localhost:5432/ecs_test?sslmode=disable
NODE     ?= node-1

.PHONY: build test vet check linux clean run-apiserver run-controller run-agent tenant db

build:
	go build -o $(BIN)/apiserver  ./cmd/apiserver
	go build -o $(BIN)/controller ./cmd/controller
	go build -o $(BIN)/agent      ./cmd/agent
	go build -o $(BIN)/ecsctl     ./cmd/ecsctl
	go build -o $(BIN)/ecsadm     ./cmd/ecsadm
	go build -o $(BIN)/proxy      ./cmd/proxy

linux:
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o $(BIN)/linux-amd64/agent      ./cmd/agent
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o $(BIN)/linux-amd64/apiserver  ./cmd/apiserver
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o $(BIN)/linux-amd64/controller ./cmd/controller

test:
	TEST_DATABASE_URL="$(TEST_DSN)" go test ./...

vet:
	go vet ./...

check: vet test
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build ./...
	GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build ./...

db:
	createdb ecs 2>/dev/null || true
	createdb ecs_test 2>/dev/null || true

tenant: build
	$(BIN)/ecsadm -dsn "$(DSN)" -name $(NAME)

run-apiserver: build
	$(BIN)/apiserver -dsn "$(DSN)"

run-controller: build
	$(BIN)/controller -dsn "$(DSN)"

run-agent: build
	$(BIN)/agent -dsn "$(DSN)" -node $(NODE) -runtime fake

clean:
	rm -rf $(BIN)
