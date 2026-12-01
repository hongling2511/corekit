// Command racy writes one variable from two goroutines with nothing
// ordering the writes: built with -race, it reports the race and exits 66.
package main

import (
	"fmt"
	"sync"
)

func main() {
	var n int
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			n++
		}()
	}
	wg.Wait()
	fmt.Println("done")
}
