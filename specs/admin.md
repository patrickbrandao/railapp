# admin — Serviço de Administração, Controle Remoto e Topologia OSPF (`railapp-admin`)

> Especificação do serviço administrativo web e CLI do RailApp.
> Versão do documento: **0.1** · Data: 2026-12-01

---

## 1. Objetivo

O **`railapp-admin`** é o software administrativo unificado do ecossistema RailApp, composto por:

1. **Servidor HTTP/WebSocket + Interface Web (`AdminConsole`)**:
   - Bind padrão na loopback local (`127.0.0.1:48180` e `[::1]:48180`) **e** na loopback única de cada servidor (`<server.lo4>:48180` e `[<server.lo6>]:48180`), configurável por `LISTEN_ADDR` / `--listen` (sem expor em interfaces WAN);
   - Assets estáticos servidos de `/usr/share/railapp-admin` (`RAILAPP_ADMIN_WEB_DIR` / `--web-dir`);
   - Binário estático Go (`CGO_ENABLED=0`) instalado em `/usr/local/bin/railapp-admin`, supervisionado por `railapp-admin.service` (`systemd`).
2. **CLI Administrativa completa**:
   - Invocada diretamente pelo mesmo binário (`railapp-admin overview`, `servers`, `vlinks`, `tunnels`, `ospf`, `topology`, `events`, `exec`, `commands`, `kv`).

---

## 2. Arquitetura de Controle Remoto e Telemetria

### 2.1 Alteração remota de configurações (via `kvsync`)
Todas as mutações administrativas são publicadas no workspace `"railapp"` do `kvsync` e replicadas em tempo real para todos os nós:
- `servers/<srvid>` (`kvsync.server`) → materializado em `/etc/railapp/server.ini` e `/etc/railapp/servers/<srvid>.ini`;
- `vlinks/<srvid>/<name>` (`kvsync.vlink`) → reconciliado bidirecionalmente em `/etc/railapp/vlinks/<name>.ini`;
- `tunnels/<name>` (`kvsync.tunnel`) → materializado em `/etc/railapp/tunnels/<name>.ini`;
- `ospf/<srvid>` (`kvsync.ospf`) → materializado em `/etc/railapp/ospf.ini`.

### 2.2 Comandos operacionais remotos (via `kvsync`)
Ordens operacionais são publicadas em `commands/<srvid>/<uuid>` (`kvsync.command`) e respondidas pelo nó alvo em `command_results/<srvid>/<uuid>` (`kvsync.command_result`), funcionando inclusive para nós `edge` e `satellite` atrás de NAT:
- `reconcile`: dispara reconciliação imediata do `kvmesh`;
- `discover-vlinks`: descobre interfaces locais e publica vlinks;
- `mesh-plan` (`apply=true|false`): planeja e opcionalmente aplica túneis auto-mesh;
- `ospf-overload` (`overload=on|off`): ativa/desativa modo manutenção RFC 6987 (`65535`);
- `service-restart` / `service-reload` (`service=railapp-kvsync|railapp-netd|railapp-ospf|railapp-admin|frr`).

### 2.3 Telemetria de runtime e Topologia OSPF
- Cada `railapp-kvsync` expõe `GET /v1/railapp/telemetry` com snapshot leve do nó (status `systemd`, `/run/railapp/ospf-state.json`, métricas de host e peers);
- O `railapp-admin` combina o LSDB OSPF do FRR (`vtysh -c "show ip ospf database router json"`), o inventário do `kvsync` e as telemetrias dos nós, executando **Dijkstra all-pairs** para calcular os menores custos relativos e caminhos (hops, túneis, latência estimada) de **qualquer servidor para todos os demais**.

---

## 3. API HTTP/WebSocket (`/api/v1/...`)

- `GET /api/v1/overview` — resumo consolidado da malha;
- `GET /api/v1/servers`, `PUT /api/v1/servers/{srvid}`, `PUT /api/v1/servers/{srvid}/ospf`;
- `GET /api/v1/vlinks`, `PUT /api/v1/vlinks/{srvid}/{name}`, `DELETE /api/v1/vlinks/{srvid}/{name}`;
- `GET /api/v1/tunnels`, `PUT /api/v1/tunnels/{name}`, `DELETE /api/v1/tunnels/{name}`, `POST /api/v1/tunnels/plan`;
- `GET /api/v1/topology` — grafo OSPF e matriz all-pairs de menores custos;
- `GET /api/v1/events` e `WS /api/v1/events/stream` — log histórico e stream ao vivo de eventos `kvsync`;
- `GET /api/v1/commands` e `POST /api/v1/commands` — histórico e disparo de comandos remotos;
- `GET /api/v1/kv/keys`, `GET|PUT|DELETE /api/v1/kv/key/{key}` — inspeção direta de chaves `kvsync`.
