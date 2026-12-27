package main

import "gorm.io/gen"

func main() {
	g := gen.NewGenerator(gen.Config{})
	g.ApplyBasic()
}
