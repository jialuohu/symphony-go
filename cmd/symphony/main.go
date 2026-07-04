package main

import (
	"os"

	"github.com/jialuohu/symphony-go/internal/service"
)

func main() {
	os.Exit(service.RunMain(os.Args[1:]))
}
