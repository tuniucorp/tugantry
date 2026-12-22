FROM node:24-alpine

WORKDIR /app
COPY server.mjs ./

RUN addgroup -g 10001 -S worker && adduser -u 10001 -S worker -G worker
USER 10001:10001

ENV PORT=8899
EXPOSE 8899

HEALTHCHECK --interval=10s --timeout=3s --start-period=5s --retries=6 \
  CMD ["node", "-e", "fetch('http://127.0.0.1:8899/healthz').then(r=>{if(!r.ok)process.exit(1)}).catch(()=>process.exit(1))"]

CMD ["node", "server.mjs"]
