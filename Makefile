.PHONY: build test vet check run dev backup docker smoke

build:
	go build -o scriptwriting-app .

test:
	go test -count=1 ./...

vet:
	go vet ./...

# One command for the whole local gate: build + vet + tests.
check: build vet test

# Smoke test a running instance (default http://localhost:8080).
# Usage: make smoke BASE_URL=http://your-domain
smoke:
	./scripts/smoke.sh $${BASE_URL:-http://localhost:8080}

run: build
	./scriptwriting-app

# Local dev: generate a throwaway secret so `make dev` works out of the box.
# Production must set SCRIPTWRITER_SESSION_SECRET explicitly (the app refuses
# to start without it).
dev:
	SCRIPTWRITER_SESSION_SECRET="$$(openssl rand -hex 32)" \
	SCRIPTWRITER_DB=./dev.db \
	PORT=8080 \
	go run .

backup:
	./scripts/backup.sh

docker:
	docker build -t scriptwriter .
