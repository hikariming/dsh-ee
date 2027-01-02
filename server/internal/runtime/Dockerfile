FROM node:24.16.0-bookworm-slim
WORKDIR /opt/dsh-runtime
RUN npm install --global @deepseek-ai/dsh@0.4.0-rc.2
# 员工常用的命令行工具；持久卷第一次挂载时沿用这两个目录的属主，所以要先建好。
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates git python3 ripgrep \
  && rm -rf /var/lib/apt/lists/* \
  && install -d -o node -g node /tmp/dsh-ee-work /tmp/dsh-ee-home
USER node
