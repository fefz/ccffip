# CFData 内网测速控制器（主机 Go 控制台 + SSH 原生 worker）

这是当前已部署控制器的**真实 Go 源码与 Python 远程 worker 的可复用、脱敏发布包**，不是测量结果或空壳示例。仓库绑定 `fefz/ccffip` 的 `main`，不自动更改任何资源索引。本目录不会被根目录源列表规则当成测速源。

## 来源、边界与重要警告

- 发布前，使用原工程目录、Go 1.24.4、`go build -o <export>/controller-rebuilt .` 重建，所得 SHA256 与安装文件及运行进程的 executable **逐字节一致**：`9988caca31f73ef7189bf91d02c6f2234d265c4fd8fe70b44367aaa10bcfc826`。因此不是凭文件名猜测源码版本。
- 安装的 `remote.py`、`remote_worker.py`、`tunnel.py` 与原工程副本逐一核对哈希。公开版再移除了真实跳板/路由地址、私人 Host 白名单及旧 GitHub token 文件路径，改用运行时配置，补充主跳板强制主机密钥校验。**公开版有这些明确修改，不宣称其二进制与生产安装包相同；这些修改没有部署到线上。** 逐文件原始/公开哈希与修改清单见 `PROVENANCE.json`。
- 真正发流量的引擎是独立的 [PoemMisty/CFData-WEB](https://github.com/PoemMisty/CFData-WEB)。本目录提供完整 worker；**内网实际原生二进制及对应源码现已另行发布为 [GitHub Release](https://github.com/fefz/ccffip/releases/tag/cfdata-native-20261202-775d67ed4307)**，安装/校验/精确重建见 [`../cfdata-native/README.md`](../cfdata-native/README.md)。二进制不混入本控制器源码目录。
- 现用原生程序：Go 1.25.4、linux/amd64、revision `227dbf43025ca4b16f94c3ddde48307d30c52c76`、`vcs.modified=true`，SHA256 `775d67ed4307c0f96bae2681365978c0b79c41a4243877d1844f08c73bfd6d41`。**已恢复真实本地修改源码并以相同工具链独立重建，SHA256 与只读取回的内网安装文件一致**，不再是修改源码缺失。上游 checkout 本身没有这些补丁；同一 Release 附完整对应源码、实际修改补丁、依赖源码/许可证及已执行通过的重建脚本。本次只验证帮助，不重新测速。
- 没有复制任务历史、输入源快照、测速日志/结果、运行缓存、MMDB、SSH 库存、任何凭据或现网服务文件。原生引擎遵循上游 GPL-3.0-or-later，附对应源码/原始许可证；未替本控制器臆造授权。

> **写入行为必须先了解：** “Top3 结果发布”需要手动预览确认，不随测速自动发布；但当前生产逻辑中的**源文件清理会自动执行**。新手动任务成功后，v3 合约会按原生证据清理参与源文件中低于 20 Mbps 的主机、以及没有任何数值测速证据的明确下载失败主机。同一 IP 的多端口按最快数值归类，删除匹配主机的行（不是只删一个端口），可能涉及源清单内多个文件。保留这个真实行为，而不是把危险功能隐藏成“只读测速”。没有写 token 时写入失败并留下审计，不会因此变为无清理意图的任务。仅浏览/预览不会启动扫描。

## 架构与文件

```text
浏览器 -- Basic Auth / 同源 JSON / CSRF --> Go HTTP/UI 控制器
       -- GitHub API --> fefz/ccffip main（主机读源、手动发布、自动源清理）
Go --> Python remote_worker.py --> SSH 主/备跳板
   --> Tailscale 路由 --> 路由器已有 Docker 容器 debian
   --> 生成的 run.sh --> /usr/local/bin/cfdata-web -cli -github=false
```

- `main.go`、`server.go`：HTTP、任务生命周期、锁、持久化、恢复与认证。
- `native.go`、`enhancements.go`、`selection.go`：源展开、原生 CLI 参数、结果解析、阈值与 Top3。
- `publish*.go`、`github_publish.go`：动态列出 `data/` 既有普通文件，预览/人工确认/写前 SHA 校验/写后逐字节回读。
- `source_cleanup*.go`：版本化自动源清理、持久审计、Git Data 原子提交与重试。
- `ssh_jump.go`、`ssh_authorization.go`：任务固定跳板选择及过期 SSH 授权提示观察。
- `ui*.go`：编译内嵌 HTML/JS/CSS，不依赖外部字体或脚本。
- `remote.py`：有界 SSH 传输；`remote_worker.py`：归档发送、生成真实原生执行脚本、轮询、取消及退出证据。
- `tunnel.py`：可选 Quick Tunnel；仅负责访问入口，独立于扫描；需要官方 cloudflared。
- `*_test.go`、`test_*.py`：离线 fixture 回归。会写 GitHub 的 opt-in 集成测试、真实扫描验证器和历史绑定的部署脚本刻意未发布。

## 依赖与编译

控制器主机：Linux、Go >= 1.24（`go.mod`；标准库，无第三方模块，因此不需要 go.sum）、Python >= 3.11（标准库，见 `requirements.txt`）、OpenSSH client、sshpass、systemd；部分 UI 合约单元测试使用 Node.js，缺失时测试会报告跳过。可选 cloudflared 位于 `/usr/local/bin/cloudflared`。

跳板：已授权连接路由器的 OpenSSH、Tailscale；默认 Tailscale 位于 `/usr/local/bin/tailscale`，备跳板使用 `/usr/bin/tailscale`。路由器：已经存在的 `debian` Docker 容器，不会由此包创建/重建。容器需要 Bash、flock、tar、base64、procps、可读 `/proc`、兼容原生 CFData-WEB；不需要 Python。容器运行用户 `debian` UID/GID 1000，挂载 `/data/cfdata` 可写。

```sh
# 在本目录执行；产物留在 build/，不替换任何运行中的服务。
mkdir -p build
go build -o build/cfdata-controller-host .
go test -race -count=1 ./...
python3 -m unittest -v test_remote_worker test_worker_state test_ssh_jump test_public_config
```

上述测试只使用 fixture、mock HTTP/SSH、本机临时进程/临时文件；不运行真实 CFData、不访问内网、不向 GitHub 提交。`test_worker_state` 的模拟原生进程实际 executable 是 Python，只模拟 argv 供身份验证测试，不能当作真实测速证明。测试临时文件遵循 `TMPDIR`。

## 部署示例：只安装，不自动扫描

下面仅供**新部署**参考；不要把示例命令直接用于已有服务覆盖升级。发布本包本身没有安装、重启或启动任何服务。

1. 先离线编译测试。将 `build/cfdata-controller-host` 与 `remote.py`、`remote_worker.py`（可选 `tunnel.py`）安装到 `/opt/cfdata-controller/`；保留脚本可执行权限，程序目录不允许其他用户改写。
2. 在路由器现有 `debian` 容器内单独准备 `/usr/local/bin/cfdata-web`，核对原生程序 SHA256/来源和 flags。建立 `/data/cfdata/web-remote-workers` 并归 `1000:1000` 所有。可选的 `locations.json`/`GeoLite2-ASN.mmdb` 从已有 `/data/cfdata` 复制进单次 worker；不要把它们或下载凭据提交到仓库。
3. 将 `examples/controller.env.example` 复制为本地 `/etc/cfdata-controller/controller.env`，按环境修改地址与路径。`CFDATA_JUMP_HOSTS` 必须恰好两个逗号分隔主机名/IPv4；只有一个跳板时可重复同一主机。默认 `.invalid` 域名故意不可用，不能误连原作者环境。
4. 预先通过可信渠道核对 SSH 公钥：主机上的 `/etc/cfdata-controller/jump_known_hosts` 用于主跳板；**每台跳板**上的 `/etc/cfdata-controller/router_known_hosts` 用于路由器（路径由 `CFDATA_ROUTER_KNOWN_HOSTS` 指定）。不要把未经核验的 ssh-keyscan 当作独立身份验证，也不要关闭 StrictHostKeyChecking。主/备跳板均须获得真实的 Tailscale SSH 授权。
5. 私下建立 `/etc/cfdata-controller/password`（至少 12 字符，root:root、0600），配置非敏感 `CFDATA_AUTH_USER`。本包不提供默认密码。不要在聊天/终端历史或公开配置中填入密码。未设置 `CFDATA_AUTH_PASSWORD_FILE` 的直接启动会没有 Basic Auth，**只能用于隔离的本机开发；不要暴露公网**。示例 unit 的 ExecStartPre 会要求密码文件存在。
6. `SSHPASS`（主跳板密码）、`GH_TOKEN`（GitHub 凭据）仅通过受信任的运行时秘密注入设施提供给 systemd manager 或前台环境；示例通过 `PassEnvironment=SSHPASS GH_TOKEN` 传递，不包含秘密 EnvironmentFile。不要将明文值写入 unit、示例、代码或命令历史。manager 内存环境在重启后丢失，需重新注入；本包不承诺凭据跨重启持久化。读取公共 GitHub 不一定需要 token，写入需要相应权限。
7. 审核后将 `examples/cfdata-controller.service` 复制到 systemd 单元目录，执行 daemon-reload 后**人工** start。示例没有 `[Install]` 段，不自动 enable，不附带启用的 timer/cron。应用启动不调度新测速；但会恢复历史状态并重试已有合约的源清理，所以新部署必须使用空数据目录，不要复制生产 runs。
8. 打开 `http://127.0.0.1:18091`，确认未认证得到 401，认证后浏览 UI。需要公网入口时再人工安装可选 tunnel unit；共享 `CFDATA_PUBLIC_HOST_FILE`，只在 Basic Auth 有效后启用。Quick Tunnel 地址临时且可能改变；其脚本使用官方 cloudflared 的 `--quick-service`，需核对已装版本支持。没有做公网部署或真实测速的自动安装脚本。

### 运行时配置与固定约束

| 设置 | 说明 |
|---|---|
| `CFDATA_REMOTE_WORKER` | 指向安装的 `remote_worker.py`；缺失会走主机本地 native 分支，不是内网远程模式 |
| `CFDATA_JUMP_HOSTS` | 两个主跳板地址，仅用于有界预检/只读重试；启动变更只发送一次 |
| `CFDATA_JUMP_KNOWN_HOSTS` | 控制器主机上的已核验主跳板公钥文件 |
| `CFDATA_ROUTER_TARGET` | 路由器 `user@hostname`/`user@IPv4`；不包含密码 |
| `CFDATA_ROUTER_KNOWN_HOSTS` | 跳板上的路由器公钥文件 |
| `CFDATA_TAILSCALE_BIN` | 主跳板上 Tailscale 可执行路径 |
| `CFDATA_STANDBY_SSH_HOST` | 可选独立备跳板；必须同时具备下述 systemd credentials |
| `CREDENTIALS_DIRECTORY` | systemd 提供；`cfdata-standby-password`、`cfdata-standby-known-hosts`，不共用主跳板密码/信任库 |
| `CFDATA_AUTH_PASSWORD_FILE` / `CFDATA_AUTH_USER` | Basic Auth 密码文件与用户 |
| `CFDATA_PUBLIC_HOST_FILE` | 单个允许的公网 Host；只读文件，不是任意 URL 白名单 |
| `SSHPASS` / `GH_TOKEN` | 主机运行时秘密；不得加入公开文件 |

`-listen` 默认 `127.0.0.1:8081`，示例使用 `127.0.0.1:18091`；`-data` 由示例设为 `/var/lib/cfdata-controller`。HTTP Host 内建只允许这些本机地址/端口与对应 localhost，加上公网 Host 文件的精确值；改监听地址不自动扩大 Host 白名单。`-proxy-target` 只是独立固定反代模式，不使用控制器的上述认证，应仅置于受信任且已认证的上游之后。

仍保留生产结构约束：root SSH、已有容器名 `debian`、容器用户 `debian` UID/GID 1000、内层路径 `/data/cfdata/web-remote-workers`、原生程序路径 `/usr/local/bin/cfdata-web`。换结构需有意识地修改并测试源码，不能仅改一个环境变量就声称适配任意宿主。默认 SSH control socket 位于 `/run/cfdata-controller-ssh-%C`。

`examples/measurement-scheduler.disabled.sh` 是 `exit 0` 的禁用占位，不是可启用的扫描脚本；本包没有 timer、cron 或原生工具交互式定时任务配置。systemd 应用启动与自动扫描是两回事。

## 输入、测速与人工结果发布

1. 选择仓库根目录 `*.txt` 源；`*-sources.txt` 内只接受本仓库 main 的 raw URL，展开时固定到所选真实 commit，验证 blob SHA。展开去重 key 是 `IP:port`，不同端口不合并；输入端点按字符串排序，而非保持源文件顺序。最多 100 个选择、200 个展开文件、20,000 个端点、嵌套深度至 4；仅支持可公网路由的 IPv4 入站端点（拒绝私网、保留网段与任意外部 URL）。
2. `limit=0` 表示不截断输入；`concurrency=1..500` 是扫描并发，下载 worker 固定为 1。UI 输入最低 Mbps，传给原生程序前除以 8 为 MB/s；原生结果数值乘以 8 得到独立标记的 Mbps，实际 Colo 来自原生输出，不从源文件标签臆测。
3. `speed_limit=0` 表示不按达标个数提前停止。现用原生版本的 0 会禁止下载，所以 worker 映射为 20001；正 N 表示达标数量上限，不是候选数、尝试数或扫描数。提前停止可能导致未测全和 Top3 不足，不能宣传为全量测速。
4. 每次生成隔离 config，原生 CLI 显式 `-github=false`，不会携带 GH_TOKEN。主机 Python 传输进程仍有运行时环境，须视作可信代码。单任务锁 + 内层全局 flock，精确核对进程 argv/配置路径后才允许取消。丢失 SSH 响应不盲目重发启动；区分 RUNNING、NOT_STARTED、ORPHANED、UNKNOWN，只有 worker.exit 才代表观察到的远程退出，不能用缺少文件推断仍活着。
5. 只有真实有限正数速度参与结果：同一实测 Colo、按速度降序、每主机最快端口；优先达标，不足时用已测正数低速补足至 3，仍不足则显式短缺，绝不构造零速/失败/未测节点。UI 标记补位，发布标签保持 `IP:port#Mine-<label>-NN-<Mbps>Mbps`，没有额外补位后缀。结果下载区分别保留 native/raw、qualified 与 selected。
6. 结果发布目标动态列出 `data/` 已存在的普通文件（拒绝符号链接、路径穿越、截断 tree 等）；非标准目标需要明确实测 Colo。标准映射：HKG→`data/hk.txt`、SIN→`data/sg.txt`、ICN→`data/kr.txt`、TPE→`data/tw.txt`、NRT→`data/ip.txt`，前三条之外的 TW 同样采用 0.1 MB/s 资格底线，JP 为 0.01 MB/s；这些是资格底线，不排除真实正数补位。
7. 必须预览旧内容和候选、确认精确目标、候选摘要和上次 blob SHA；写前再次验证，保存 pending 审计，写后按字节及 blob SHA 回读。空候选不覆盖；对完成任务的 Top3 **不会自动写 GitHub**。

### 自动源清理与恢复

- 新 `/api/run` 服务端生成 v3 合约：成功完成后数值速度严格 `<20 Mbps` 或明确下载失败（该主机无任何数值证据）进入删除候选；同主机任何端口的最快速度达到阈值即保护。未测/日志缺失不自动等于失败，失败不伪装为零速。
- 以当次合约内固定源列表为边界，验证 input 哈希和源快照；重新读取当前 HEAD/目标文件，再过滤匹配主机，保留非候选、注释、BOM、换行和原模式。v1 保持 `<5 Mbps` 且不删失败；v2 `<20 Mbps` 且不删失败；v3 才加入失败清理。不追溯给旧历史补合约。
- Git Data 原子提交并发更新使用非 force；审计在任务数据目录持久化，进程内串行化发布。后台每 30 秒检查未验证的已完成合约，自动最多 5 次（至少间隔一分钟）；手工 retry 只重试源清理，不重新测速。**这些是 GitHub 清理重试，不是测量调度。**
- 不要用生产 `runs/` 测试程序，也不要运行从别处找来的 verify/deploy 脚本。此包只证明源码对应关系、离线构建和回归，不宣称所有目标网络或上游新版本已经实测兼容。

时间：任务 ID、Started/Ended 持久字段使用 UTC；示例 `TZ=Asia/Shanghai` 影响系统/本地日志，浏览器时间显示还可能遵循浏览器所在时区。请保留 UTC ID 作为唯一任务标识。
