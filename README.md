# go-cache-proxy

## 项目说明

`go-cache-proxy` 是一个基于内存的 HTTP 缓存代理服务。它缓存可缓存的 GET 响应，支持 TTL 过期、LRU 淘汰、请求合并、缓存预热、统计查询和缓存清理，适合作为 API 网关前的轻量级缓存层。

启动时通过 `-upstream` 指定上游服务，例如：

```bash
go run ./cmd -upstream http://localhost:9000
```

常用接口：

- `GET /healthz`：健康检查
- `GET /stats`：缓存统计
- `POST /cache/clear`：清空缓存
- `POST /warm`：提交 `{ "urls": ["/path"] }` 预热路径

## 标准命令

```bash
go build ./...     # 编译
go test ./...      # 测试
go vet ./...       # 静态检查
go run ./cmd -upstream http://localhost:9000  # 启动
```

## Docker 命令

```bash
docker build -t go-cache-proxy .
docker run -it go-cache-proxy:latest
docker build --platform linux/arm64 -t go-cache-proxy .
```
