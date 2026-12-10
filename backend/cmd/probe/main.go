package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"time"

	"vms/internal/config"
	"vms/internal/storage"
)

func main() {
	cfg, err := config.Load()
	if err != nil { fmt.Fprintln(os.Stderr, err); os.Exit(1) }
	if cfg.WoPan.AccessToken == "" {
		fmt.Println("请先设置 WOPAN_ACCESS_TOKEN 环境变量（或 .env 文件）")
		os.Exit(1)
	}
	a := storage.NewWoPanAdapter(cfg.WoPan.AccessToken, cfg.WoPan.RefreshToken, cfg.WoPan.FamilyID, cfg.WoPan.RootDirID)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	result, err := a.Probe(ctx)
	if err != nil { fmt.Fprintln(os.Stderr, "probe failed:", err); os.Exit(1) }
	out, _ := json.MarshalIndent(result, "", "  ")
	fmt.Println("=== 联通云盘接口探测结果 ===")
	fmt.Println(string(out))
	fmt.Println("\n=== 结论 ===")
	if result.RangeSupported {
		fmt.Println("直链支持 Range：回放可走边下边播，秒开。")
	} else {
		fmt.Println("直链不支持 Range：回放走预拉取兜底（几秒等待）。")
	}
	if result.DeleteSupported {
		fmt.Println("删除接口可用：生命周期清理可自动执行。")
	} else {
		fmt.Println("删除接口不可用：只能标记过期 + 手动清理。")
	}
}
