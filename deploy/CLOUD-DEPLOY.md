# 云端部署说明（阿里云 47.99.2.239）

2026-11-27 重建时确认的部署形态，脱敏存档。

## 布局

- 云机 repo：`/root/codearts2api-hardened`（源码树，`config.json`/`.env`/`auths/`/`data/` 不入库、不覆盖）
- 容器：`codearts2api`，镜像 `codearts2api-hardened-main-codearts2api`
- 监听：容器内 `:7866` 只绑回环；对外走宿主机 nginx 443（`ali.lzdhfcxbfjfnc.dpdns.org/v1`）
- 回滚：换二进制前给旧镜像打 tag，例：`docker tag codearts2api-hardened-main-codearts2api codearts2api-hardened-main-codearts2api:rollback-<日期>`

## 热修流程（换二进制不重构建）

见 [Dockerfile.hotfix](Dockerfile.hotfix) 头部注释，四步：本地交叉编译 → scp → hotfix 镜像 → `compose up -d --no-build --force-recreate`。

部署前把云端 repo 源码树备份：`tar czf /root/ca-src-backup-<日期>.tgz`（排除 `auths/`、`data/`）。

## 验证清单（2026-11-27 实际跑过的）

- 容器 Up，日志 `listening on :7866`，无 error
- token 续期 ok、签到 ok（三种活动「已领取」且 ok=true）
- `curl 127.0.0.1:7866/v1/models` 与公网域名各 200
- 容器内 `grep -ac auto_trim_media /app/codearts2api` = 1（确认新二进制真进去了）
- 面板 200
