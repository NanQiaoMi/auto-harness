BINARY := app

build:
    go build -o $(BINARY) .

test: build
    go test ./...

clean:
    rm -f $(BINARY)
