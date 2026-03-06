BIN_DIR := bin

.PHONY: all server client clean

all: server client

server:
	go build -o $(BIN_DIR)/s2h-server ./cmd/s2h-server

client:
	go build -o $(BIN_DIR)/s2h-client ./cmd/s2h-client

clean:
	rm -rf $(BIN_DIR)
