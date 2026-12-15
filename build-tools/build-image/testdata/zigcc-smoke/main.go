// Command zigcc-smoke is a minimal cgo program that zigcc-smoke-test.sh cross-compiles for every build image target.
package main

// #include <stdio.h>
// void hi(void) { puts("hi"); }
import "C"

func main() { C.hi() }
