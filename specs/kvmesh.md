# kvmesh — Orquestração de malha kvsync, replicação de manifestos e provisionamento MVP

> Especificação da topologia de sincronia `kvsync` por `role`, descoberta de pares via `server.address`, convenção de chaves de `vlinks` e `tunnels`, materialização contínua em `/etc/railapp/`, planejador *auto-mesh* Fase 1 e provisionador Linux (`railapp-netd`).
> Versão do documento: **0.2** · Data: 2026-11-28
>
> Este documento integra `./specs/go-standard.md`, `./specs/kvsync.md`, `./specs/servers.md`, `./specs/vlinks.md` e `./specs/tunnels.md` em um ciclo contínuo de desenvolvimento e operação em produção.

As palavras **DEVE**, **NÃO DEVE**, **PODE** e **RECOMENDA-SE** têm o sentido
normativo usual: DEVE é obrigatório, PODE é opcional, RECOMENDA-SE é o
caminho preferido salvo motivo contrário.

---

## 1. Objetivo

O `kvmesh` é a camada de orquestração executada no daemon `railapp-kvsync` (em
conjunto com `railapp-netd` e `railappctl`) que fecha o ciclo operacional da
malha RailApp:

1. **Descoberta e manutenção de pares `kvsync`:** conecta automaticamente os
   servidores segundo `server.role` (`core`, `edge`, `satellite`) utilizando os
   endereços declarados em `server.address` (`./specs/servers.md`).
2. **Replicação declarativa no workspace `"railapp"`:** publica e materializa
   continuamente os manifestos de `servers`, `vlinks` e `tunnels` entre o banco
   SQLite do `kvsync` e o diretório `/etc/railapp/`.
3. **Planejamento *auto-mesh* Fase 1 e provisionamento Linux (`railapp-netd`):**
   gera túneis automáticos entre `vlinks` compatíveis e reconcilia loopbacks
   (`lo4`/`lo6`) e interfaces de túnel nativas no kernel Linux.

### 1.1 Política de segurança do transporte na Fase v1

Na fase inicial (**v1**), a comunicação HTTP/WebSocket do `kvsync`/`kvmesh`
entre servidores **PODE operar aberta (`http`/`ws` sem TLS e sem token)** na
porta padrão `48100`. Segurança e criptografia do transporte `kvsync`/`kvmesh`
**não** são bloqueadoras nesta fase: o objetivo prioritário da v1 é garantir
convergência estável, provisionamento funcional e operação contínua em produção,
ficando o endurecimento criptográfico do transporte reservado para fase futura.

---

## 2. Porta padrão, escuta e resolução de `server.address`

1. **Porta padrão:** o daemon `railapp-kvsync` **DEVE** escutar por padrão na
   porta TCP **`48100`** (`LISTEN_ADDR=:48100`, sobrescrevível via flag
   `-listen` ou variável de ambiente `LISTEN_ADDR`), aceitando IPv4 e IPv6 em
   HTTP/WebSocket (`/v1/...`).
2. **Formato de `server.address`:** cada servidor publica em `servers/<srvid>`
   sua lista CSV `address` (ex.: `198.18.7.2,2001:db8:128::2,cloud01.example.net`
   ou `198.51.100.10:48100`).
3. **Resolução de destino:** para cada item da lista `address` (na ordem
   declarada):
   - Se contiver porta explícita (`host:porta` ou `[ipv6]:porta`), usa a porta
     declarada;
   - Se omitir porta, assume a porta padrão **`48100`**;
   - O cliente tenta conectar nos itens em ordem de prioridade e faz *failover*
     automático em caso de indisponibilidade, com reconexão exponencial (`1s` a
     `30s` com jitter).

---

## 3. Regras de topologia de conexões por `role`

A topologia abaixo governa **exclusivamente** as conexões de sincronização
`kvsync` (sem restringir decisões de túneis de dados):

1. **`core` ↔ `core` (*full-mesh* sem duplicidade):**
   - Todo servidor `core` mantém conectividade com todos os demais servidores
     `core` ativos (`status == "on"`, `address != ""`).
   - **Regra anti-duplicação de WebSocket:** entre dois servidores `core` com
     códigos `srvidA < srvidB`, **apenas o servidor de menor `srvid` (`srvidA`)
     inicia a conexão ativa** contra `srvidB`. Como o stream `/v1/stream` é
     bidirecional após `hello`/`welcome`, uma única conexão sincroniza ambos os
     sentidos.
   - Caso ocorra conexão duplicada com o mesmo `AgentUUID` remoto, o servidor
     receptor **DEVE** encerrar a sessão anterior mantendo apenas a mais
     recente (`./specs/kvsync.md` seção 10.9).
2. **`edge` → `core`:**
   - Todo servidor `edge` inicia conexões ativas apenas para servidores `core`
     ativos (`status == "on"`, `address != ""`).
   - Servidores `edge` **NÃO** iniciam conexões entre si.
3. **`satellite` → `edge` (com fallback para `core`):**
   - Todo servidor `satellite` seleciona até **`5`** servidores `edge` ativos
     com `address != ""` (ordenação determinística por hash estável de
     `(meu_srvid, remote_srvid)` para balancear carga entre edges) e inicia
     conexões ativas contra eles.
   - **Fallback obrigatório:** se não houver nenhum servidor `edge` ativo com
     `address != ""` na malha (ou houver menos de `5` edges), o servidor
     `satellite` **DEVE** completar suas conexões (até o limite de `5`)
     conectando-se diretamente a servidores `core` ativos.

---

## 4. Convenção de chaves no `kvsync` (workspace `"railapp"`)

Todos os manifestos da malha trafegam no workspace **`"railapp"`** do `kvsync`:

| Entidade | `type` no envelope | `payload.key` | `payload.value` | Materialização local |
|---|---|---|---|---|
| **Server** | `"kvsync.server"` | `"servers/<srvid>"` | Objeto JSON de 13 campos (`./specs/servers.md`) | `/etc/railapp/servers/<srvid>.ini` (e `/etc/railapp/server.ini` para o `crid` local) |
| **VLink** | `"kvsync.vlink"` | `"vlinks/<srvid>/<name>"` | Objeto JSON de 23 campos (`./specs/vlinks.md`) | Apenas leitura/cache global; o próprio servidor publica seus `/etc/railapp/vlinks/*.ini` locais |
| **Tunnel** | `"kvsync.tunnel"` | `"tunnels/<name>"` | Objeto JSON de 65 campos + `params` (`./specs/tunnels.md`) | `/etc/railapp/tunnels/<name>.ini` (`0600`) para todos os túneis em que o servidor local participa |

Regras de sincronia de arquivos locais:

1. **Publicação de `vlinks` locais:** cada servidor lê `/etc/railapp/vlinks/*.ini`
   e publica suas chaves `"vlinks/<meu_srvid>/<name>"` no `kvsync` (marcando
   `status = 0` se um arquivo local for removido).
2. **Materialização de `tunnels`:** quando uma chave `"tunnels/<name>"` muda no
   `kvsync`:
   - Se o servidor local participa do túnel (`meu_srvid == a_srvid`,
     `meu_srvid == b_srvid`, ou presente em `params.members` em `"mcast"`):
     - com `payload.status == 1`: grava atomicamente `/etc/railapp/tunnels/<name>.ini`
       com permissão `0600` (diretório `0700`);
     - com `payload.status == 0`: remove `/etc/railapp/tunnels/<name>.ini`.
   - Túneis nos quais o servidor local **não** participa não precisam ser
     materializados em `/etc/railapp/tunnels/`.
3. **Notificação ao provisionador:** após qualquer mudança materializada em
   `/etc/railapp/`, o `railapp-kvsync` (ou `fsnotify`/polling periódico em
   `railapp-netd`, padrão a cada `5s` + `SIGHUP`) dispara a reconciliação do
   kernel.

---

## 5. Planejador *auto-mesh* (Fase 1)

Para permitir operação automática ponta a ponta já na Fase 1, o CLI/orquestrador
oferece geração determinística de túneis entre os servidores ativos:

1. **Descoberta local de `vlinks` (`railappctl discover-vlinks`):**
   - Inspeciona as interfaces de rede do kernel Linux (ignorando `lo`,
     interfaces `docker*`, `br-*`, `veth*`, `cni*`, `virbr*` e interfaces de
     túnel do próprio RailApp);
   - Identifica endereços IPv4/IPv6 unicast configurados e rotas *default*;
   - Classifica automaticamente `wan4`/`wan6` (IP público/global) ou
     `lan4`/`lan6` (IP privado RFC 1918 / ULA) e gera arquivos `.ini` iniciais
     em `/etc/railapp/vlinks/` (sem sobrescrever arquivos já existentes, salvo
     flag `--force`).
2. **Geração automática de túneis (`railappctl mesh plan --apply` ou modo automático no nó `core` de menor `srvid` ativo):**
   - Para evitar conflito de geração simultânea, apenas o servidor `core` ativo
     de **menor `srvid`** (eleição determinística sem consenso extra, ex.: `001`)
     executa o planejador *auto-mesh* quando habilitado;
   - Para cada par ordenado de servidores ativos `(srvidA, srvidB)` com
     `srvidA < srvidB`, avalia os `vlinks` compatíveis (`./specs/vlinks.md`
     seção 8.2), evitando duplicar túneis no mesmo par `(a_group, b_group)`;
   - **Prioridade de protocolo na Fase 1:**
     1. `direct4` / `direct6` quando ambos os `vlinks` são `lan4`/`lan6` no
        mesmo `network` com `trusted == true`;
     2. `wireguard4` / `wireguard6` para todos os demais pares compatíveis
        (gerando par de chaves Curve25519 + PSK via `crypto/rand`, alocando
        `tunnel_id` sequencial livre em `1..16127` e porta UDP livre a partir de
        `51820` respeitando `udp_dports`);
   - Publica cada túnel em `"tunnels/<name>"` no `kvsync`, disparando a
     materialização espelhada e o provisionamento em ambas as pontas.

---

## 6. Provisionador Linux MVP (`railapp-netd`)

O daemon `./apps/railapp-netd` reconcilia de forma idempotente o estado do
kernel Linux a partir de `/etc/railapp/server.ini` e `/etc/railapp/tunnels/*.ini`:

1. **Loopbacks determinísticas (`servers.md` seção 4):**
   - Garante a existência dos endereços `lo4/32` (ex.: `169.254.252.1/32`) e
     `lo6/128` (ex.: `fd00:169:254:255::1/128`) na interface `lo` do servidor
     local (sem remover `127.0.0.1/8` ou `::1/128`).
2. **Protocolos obrigatórios no MVP (Fase 1 — Go puro via `netlink` e `wgctrl`):**
   - **Adjacências nativas:** `direct4`, `direct6` (validação da interface física
     existente, sem criar interface virtual);
   - **WireGuard:** `wireguard4`, `wireguard6` (via `golang.zx2c4.com/wireguard/wgctrl`
     + `netlink`, aplicando chave privada local, peer remoto, PSK, `AllowedIPs`
     `0.0.0.0/0,::/0`, `PersistentKeepalive`, `MTU`, `ipv4`, `ipv6`, `llv6`);
   - **Encapsulamentos nativos de kernel via `netlink`:** `gre4`, `gre6`,
     `gretap4`, `gretap6`, `vxlan4`, `vxlan6`, `ipip4`, `sit4`, `ip6tnl`
     (configurando `local`, `remote`, `key`/`vni`, `ttl`, `mtu`, `addr_gen_mode=1`,
     endereços internos e `UP`).
3. **Protocolos adiados para a Fase 2:**
   - Tipos dependentes de daemons externos (`openvpn-udp*`, `openvpn-tcp*`,
     `ipsec-natt*`, `esp*` modo `ikev2`, `macsec` modo `mka`) e tipos avançados
     (`geneve*`, `fou*`, `gue*`, `bareudp*`, `eoip*`, `erspan*`, `l2tp*`,
     `vxlan-mcast*`) são validados pelo carregador de manifestos na Fase 1,
     registrando aviso de `not_implemented_in_v1` no `railapp-netd` caso
     declarados.
4. **Remoção limpa:** interfaces criadas pelo RailApp cujo arquivo `.ini` foi
   removido ou alterado para `status=off` são derrubadas e removidas do kernel
   automaticamente.

---

## 7. Unidades `systemd` e ciclo de boot automático

Cada servidor Linux da malha executa três unidades `systemd` do RailApp (seguindo
`./specs/go-standard.md` seção 5):

1. **`railapp-kvsync.service`** (`/usr/local/bin/railapp-kvsync`):
   - `StateDirectory=railapp/kvsync`, `Environment="DATADIR=/var/lib/railapp/kvsync"`;
   - Escuta em `:48100`, executa `kvmesh`, sincroniza o workspace `"railapp"` e
     materializa `/etc/railapp/server.ini`, `/etc/railapp/servers/*.ini` e
     `/etc/railapp/tunnels/*.ini`.
2. **`railapp-netd.service`** (`/usr/local/bin/railapp-netd`):
   - `After=network-online.target railapp-kvsync.service`, `User=root`;
   - `StateDirectory=railapp/netd`, `Environment="DATADIR=/var/lib/railapp/netd"`;
   - Reconcilia loopbacks `lo4`/`lo6` e túneis elegíveis no kernel Linux.
3. **`railapp-ospf.service`** (`/usr/local/bin/railapp-ospf`, especificado em `./specs/ospf.md`):
   - `After=network-online.target railapp-kvsync.service railapp-netd.service frr.service`, `User=root`;
   - `StateDirectory=railapp/ospf`, `Environment="DATADIR=/var/lib/railapp/ospf"`;
   - Executa a sondagem ativa unidirecional 3-way (UDP `48101`), reconcilia
     OSPFv2/OSPFv3 + BFD sobre FRRouting e aplica a dupla barreira anti-loop.

---

## 8. Evoluções planejadas (Fase 2+)

> *Nota: O roteamento dinâmico OSPFv2/OSPFv3 + BFD e a telemetria ativa de latência unidirecional já estão especificados e entregues em [`./specs/ospf.md`](./ospf.md).*

- **Roteamento BGP e Babel:** provisionamento de BGP (quando `server.asn > 0` e/ou
  `tunnel.bgp == true`, usando `lo4` como `router-id`), Babel e políticas de
  compartilhamento de faixas adicionais de *workloads*.
- **Segurança de transporte `kvsync`/`kvmesh`:** mTLS/TLS obrigatório e rotação
  de credenciais do cluster.
