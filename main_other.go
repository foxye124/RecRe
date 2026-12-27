//go:build !windows

package main

import "fmt"

func main() { fmt.Println("RecRe runs on Windows only. Build it with GOOS=windows.") }
