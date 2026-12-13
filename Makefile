.PHONY: build run check browser linux
build:
	go build -trimpath -o bin/projengine ./cmd/projengine
run:
	go run ./cmd/projengine
check:
	go test -race ./...
	go vet ./...
	PYTHONDONTWRITEBYTECODE=1 python3 -m unittest discover -s test -p 'test_*.py'
browser: build
	npm run test:browser
linux:
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o bin/projengine-linux-amd64 ./cmd/projengine
