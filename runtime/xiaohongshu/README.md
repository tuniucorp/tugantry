# Xiaohongshu CLI 依赖锁定

**简体中文** | [English](README.en.md)

`pyproject.toml` 与 `uv.lock` 原样锁自上游标签 `v0.6.4`（commit `368b1cf58e4c7548c82073b949577e38ed2cb39a`）。

Runtime 镜像构建时会从锁定文件导出带哈希校验的依赖列表并通过 `--require-hashes --no-deps` 安装，随后安装固定版本的发行包 `xiaohongshu-cli==0.6.4` 且不再重新解析依赖，从而在保证依赖图可审计的前提下维持可复现构建。

升级时请先审计上游源码与锁定文件、同步替换两个文件并更新固定镜像版本，然后在发布前运行 Runtime 镜像单测。
