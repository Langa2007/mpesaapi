.PHONY: run build test frontend install clean
run:
	go run ./cmd/api
build:
	mkdir -p bin
	go build -o bin/mpesa-api ./cmd/api
test:
	go test ./...
frontend:
	cd web && npm install && npm run build
install:
	cp -n .env.example .env || true
clean:
	rm -rf bin web/dist
