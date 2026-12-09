.PHONY: build web dev test clean

build: web
	go build -o bin/coatcheck ./cmd/coatcheck

web:
	cd web && pnpm install --frozen-lockfile && pnpm build
	touch web/dist/.gitkeep

dev:
	cd web && pnpm dev

test:
	go vet ./...
	go test $$(go list ./... | grep -v -e /verification/auth$$ -e /verification/concurrency$$)
	verification/auth/run.sh
	verification/concurrency/run.sh

clean:
	rm -rf bin dist
	find web/dist -mindepth 1 ! -name .gitkeep -delete
