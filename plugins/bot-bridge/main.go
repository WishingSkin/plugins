package main

import (
	"log"

	sdk "github.com/WishingSkin/WishingSkin/pkg/plugin"
)

func main() {
	if err := sdk.ServeRuntimeV2(handleRequest); err != nil {
		log.Fatal(err)
	}
}
