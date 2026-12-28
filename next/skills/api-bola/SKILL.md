# API / 越权 / 认证绕过打法

1. **先拿接口清单**：`openapi.json`、`swagger.json`、前端 bundle 里的 fetch/axios 路径。把它们存成文件 `endpoints.txt`。
2. **写 Python 批处理脚本**（比手动敲 50 个 curl 快得多）：
   - 对每个接口发一次无认证请求（去掉 Cookie/Authorization），记录状态码、Content-Length、响应前 300 字。
   - 找出**无认证却返回 JSON 数组/对象数据**（而非 `{"code":401}` 或 HTML 登录页）的接口。
   - 对返回用户信息的接口，检查是否包含手机号、身份证、邮箱、密码哈希、订单地址等敏感字段。
3. **认证绕过常见点**：
   - JWT：弱密钥签名（常见 `secret`、`123456` 用 python hmac 重签）、`alg: none`（注意沙箱外验证要谨慎，仅在授权 scope 内测试自己的伪造身份）。
   - 密码重置/验证码逻辑：响应包泄露验证码、验证码可复用、手机号替换越权。
   - 未授权内网管理接口前缀：`/internal/`、`/admin/api/`、`/manage/` 或 header 伪造 `X-Forwarded-For: 127.0.0.1`（注意：如果 verify_cmd 依赖特殊 header，可以在 curl 里用 `-H` 指定）。

## 战果 Claim 示例（越权）
`verify_cmd` 必须是不带 Cookie 就能复现的 curl：
CLAIM: {"kind":"vuln","target":"https://api.example.com","vuln_class":"IDOR/未授权访问","location":"/api/v1/orders?id=2","title":"越权读取他人订单","plain":"不用登录就能改 id 参数看到别人的订单手机号和地址","fix":"接口强制登录并校验订单归属当前用户","verify_cmd":"curl -s -i 'https://api.example.com/api/v1/orders?id=2'","expect_status":200,"expect_contains":"收货人真实字段或订单关键片段"}
