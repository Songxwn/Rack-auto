# AGENTS.md

面向在本仓库工作的 AI agent / 协作者。与 `.cursor/rules/no-local-build.mdc` 保持一致，两者冲突时以本文件为准并同步更新。

## 项目

Rack-auto 是机房裸金属自动化装机控制台：DHCP/TFTP + iPXE 引导，Linux 走 RAMOS（Ubuntu live-server + Agent）装 qcow2 / cloud-init，Windows 走 WinPE 装 Server 2019/2025；控制面为 Web + SQLite，需要时用 IPMI / Redfish 开关机。

主要目录：`cmd/`（`rackauto` 控制面、`rackauto-agent`、`winpe-curl`）、`internal/`、`web/`、`configs/`、`deploy/`、`docs/`、`scripts/`。

## 硬规则：不在本地编译调试

- 不要在开发机或控制面上执行 `go build` / `make build` 作为交付手段，也不要让用户在本机编完再跑。
- 不要把本机编译产物（`bin/`、`dist/`）当作可运行结果或提交进仓库。
- 需要验证编译/测试时，交给 CI：`.github/workflows/ci.yml` 在 push / PR 时跑 `go test ./...`。本地只做静态阅读与改动，不要以「本机跑通了」作为结论。

## 交付流程

1. 改动后提交并推送到 GitHub。
2. 打 `v*` 标签（如 `v0.3.1`）。
3. 等 `.github/workflows/release.yml` 在 Actions 上构建并发布 [Release](https://github.com/Songxwn/Rack-auto/releases)（linux/amd64、linux/arm64，附 `SHA256SUMS`）。

## 运行时约定

- 控制面使用 Release 包里的 `rackauto` / `rackauto-agent`（v0.3.0 的包名仍带平台后缀）。
- PXE 控制面必须跑在 Linux（占用 UDP 67 / 69）；Windows 上只用于访问 Web 控制台。
- `bootstrap` 允许在 Linux 控制面直接执行（下载 ISO、写 iPXE），它不属于编译。

## 唯一例外：用户明确要求源码编译

本机 Go 1.27 若安装不完整会缺 `unicode/norm` 表（`nfcSparseValues`），导致编译失败。只有用户明确要求时才提示：

- `GOTOOLCHAIN=go1.27.4`（`Makefile` 已默认设置，可参考）
- 先 `mkdir -p bin`，再执行 `make build`，产物为 `bin/rackauto`、`bin/rackauto-agent`

即便如此，最终交付仍以 GitHub Release 为准。