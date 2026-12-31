FROM node:24.16.0-bookworm-slim
# python3 供工作流的 Python 代码节点使用；jinja2 供从 Dify 导入的模板节点使用
RUN apt-get update && apt-get install --yes --no-install-recommends python3 python3-jinja2 && rm -rf /var/lib/apt/lists/*
WORKDIR /opt/dsh-runtime
RUN npm install --global @deepseek-ai/dsh@0.2.2-rc.5
USER node
