package runtrace

import "sync"

var BootID = sync.OnceValue(NewID)
