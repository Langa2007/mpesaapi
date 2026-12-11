
.PHONY: dev run build test frontend install clean

# Start Go backend and Vue frontend concurrently
dev:
	@echo "Starting M-Pesa API and Vue frontend..."
	@trap 'kill 0' INT TERM EXIT; \
	go run ./cmd/api & \
	BACKEND_PID=$$!; \
	cd web && npm run dev & \
	FRONTEND_PID=$$!; \
	wait

# Start backend only
run:
	go run ./cmd/api

# Build Go backend
build:
	mkdir -p bin
	go build -o bin/mpesa-api ./cmd/api

# Run Go tests
test:
	go test ./...

# Build Vue frontend
frontend:
	cd web && npm install && npm run build

# Install dependencies and create environment
install:
	cp -n .env.example .env || true
	cd web && npm install

# Clean generated files
clean:
	rm -rf bin web/dist web/node_modules
