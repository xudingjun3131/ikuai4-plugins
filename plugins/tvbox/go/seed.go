package main

import _ "embed"

// seedData 是随包发布的初始来源目录；首次启动/页面抓取失败时作为兜底。
// 由构建流程用 -refresh-once 抓取生成后嵌入（见 README/Makefile）。
//
//go:embed seed/catalog.json
var seedData []byte
