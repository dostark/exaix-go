package main

import "os"

func logWaitSignals() []os.Signal { return []os.Signal{os.Interrupt} }
