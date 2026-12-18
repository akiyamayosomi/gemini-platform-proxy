//go:build !unix

package main

import "os"

func notifyHandoverSignal(chan<- os.Signal) {}
