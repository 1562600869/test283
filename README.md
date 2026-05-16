# API 版本管理与变更检测工具

基于 Go 标准库开发的 API 变更检测工具，通过定期轮询 API 接口来检测响应变化。

## 功能特性

- **端点配置**: JSON 文件定义监控的 API 端点（URL、方法、请求头、请求体、提取规则）
- **响应快照**: 首次请求保存响应快照，按日期分文件存储
  - 状态码
  - 响应头
  - 响应体 SHA256 哈希
  - 结构化字段提取
- **变更检测**: 定期请求，与最新快照对比
  - 状态码变化
  - 新增/删除的响应头
  - 响应体结构变化（JSON 字段增删）
  - 提取字段值变化
- **告警级别**:
  - Breaking: 状态码变化、字段删除
  - Non-Breaking: 新增字段、值变化
- **版本历史**: 保留最近 30 个快照
- **订阅通知**: 变更时 HTTP webhook 通知

## 使用方法

### 编译

```bash
go build -o api-monitor main.go
```

### 运行

```bash
./api-monitor --config endpoints.json --interval 5m
```

参数说明：
- `--config`: 配置文件路径，默认 `endpoints.json`
- `--interval`: 轮询间隔，支持格式如 `30s`, `5m`, `1h`

## 配置文件示例

```json
{
  "endpoints": [
    {
      "name": "api_example",
      "url": "https://api.example.com/data",
      "method": "GET",
      "headers": {
        "Accept": "application/json",
        "Authorization": "Bearer token"
      },
      "extract_rules": {
        "data_id": "id",
        "user_name": "user.name"
      },
      "webhook_url": "https://your-webhook.com/notify"
    }
  ]
}
```

## 快照存储

快照文件按端点名称分目录存储，命名格式：`{endpoint_name}_v{version}_{date}.json`

```
snapshots/
├── api_example/
│   ├── api_example_v1_2026-05-16.json
│   └── api_example_v2_2026-05-16.json
└── another_api/
    └── another_api_v1_2026-05-16.json
```

## Webhook 通知格式

当检测到变更时，会向配置的 webhook URL 发送 POST 请求：

```json
{
  "endpoint_name": "api_example",
  "timestamp": "2026-05-16T18:39:52+08:00",
  "changes": [
    {
      "type": "status_code",
      "severity": "Breaking",
      "field": "status_code",
      "old_value": 200,
      "new_value": 500
    }
  ],
  "old_snapshot": {...},
  "new_snapshot": {...}
}
```
