# 内网实际使用的 CFData-WEB 原生程序

本目录描述 GitHub Release `cfdata-native-20261202-775d67ed4307`：其中的 `cfdata-web-linux-amd64` 是从内网 Debian 容器 `/usr/local/bin/cfdata-web` 只读取回的**实际已安装文件**，不是另编译的替代品。二进制大小 8,073,400 字节，SHA256：

```text
775d67ed4307c0f96bae2681365978c0b79c41a4243877d1844f08c73bfd6d41
```

下载页面：https://github.com/fefz/ccffip/releases/tag/cfdata-native-20261202-775d67ed4307

## 构建信息和源码

- Linux / **amd64 (x86-64)**，静态链接，CGO_ENABLED=0；**不是 ARM64**。
- Go 1.25.4，upstream `PoemMisty/CFData-WEB`，revision `227dbf43025ca4b16f94c3ddde48307d30c52c76`。
- 原生 buildinfo 的 `vcs.modified=true` 保留不变。
- 已从原始成功编辑记录恢复实际本地修改，不再是“修改源码缺失”。将原始修改应用到同一上游 revision，以同一浅克隆布局和 Go 工具链重新构建，**SHA256 与内网取回文件完全相同**。`rebuild.sh` 也已在独立新目录实际运行通过。
- Release 的 `cfdata-web-corresponding-source.tar.gz` 提供完整对应源码、原有资源及实际依赖模块源码/许可证；不含 Git 历史、运行配置、令牌、任务历史或扫描数据。`native-local-changes.patch` 是真实本地修改，而非猜测实现。压缩包第三方模块源码在 `third_party/`，保留原许可证。
- 上游 README 声明 GPL-3.0-or-later，LICENSE 是 GPLv3；对应源码与本地修改按相同许可提供，附带原许可证和版权声明，不另行发明许可。

## 下载、校验、手动安装（仅新目标机器）

以下命令不启动 Web 或测速，也不配置 cron/systemd。**不要直接覆盖正在使用的内网程序**；本次操作未更换或重启它。

```sh
base=https://github.com/fefz/ccffip/releases/download/cfdata-native-20261202-775d67ed4307
curl -fL "$base/cfdata-web-linux-amd64" -o cfdata-web-linux-amd64
curl -fL "$base/SHA256SUMS" -o SHA256SUMS
# 只校验已下载的原生文件；SHA256SUMS 还包含同一 Release 其他附件。
printf '%s\n' '775d67ed4307c0f96bae2681365978c0b79c41a4243877d1844f08c73bfd6d41  cfdata-web-linux-amd64' | sha256sum -c -
uname -m  # 必须是 x86_64；不要在 ARM64 上安装运行
# 仅在确认目标没有正在使用同名文件时手动安装：
sudo install -m 0755 cfdata-web-linux-amd64 /usr/local/bin/cfdata-web
/usr/local/bin/cfdata-web -h
```

只读验证：内网安装路径在取回前后与验证结束时的 SHA256 均相同；原 Web PID 26 和启动时间未变；`-h` 返回 0，未启动扫描。容器限制读取 `/proc/26/exe`，因此本次不声称单独重新校验了运行进程映像哈希，也未修改安全设置以绕过限制。

## 重建方法和边界

下载同一 Release 中的 `rebuild.sh` 与 `native-local-changes.patch`，放在同一目录，执行：

```sh
sh rebuild.sh ./new-build-directory
```

脚本从上游精确 revision 做 depth=1 fetch，应用真实补丁，运行 Go 测试并构建，最后核对上述原生 SHA256。需要 Git、Go 的 toolchain 下载能力和模块网络访问。不要把构建输出提交进工作树；浅克隆布局会影响 Go 1.25 的模块版本元数据，完整含历史/标签克隆的输出可能不同。源码归档已包含相应依赖源码供审计/离线适配；直接从无 `.git` 的归档构建不声称获得相同的 VCS 元数据。

本次只验证了源代码单元测试、精确重建、原生帮助和下载字节；没有新测速、服务部署或网络性能承诺。已知 6 个实际运行/认证密钥值在内存中对二进制和源码逐一比对，零命中；通用凭证扫描只排除明确的 `user:pass` 帮助占位符和第三方原有测试夹具，不发布真实配置。
