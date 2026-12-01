# AGENTS.md — Guia do Projeto RailApp

Este documento apresenta o objetivo arquitetural do **RailApp**, as convenções técnicas adotadas no repositório, a **ordem correta de leitura** das especificações e o índice detalhado de cada documento em `./specs/`.

---

## 1. Objetivo do Projeto

O **RailApp** é uma plataforma de **malha de rede distribuída (*mesh*) entre servidores Linux** projetada para interconectar nós em diferentes topologias (links dedicados, múltiplos provedores, nuvens públicas, redes locais/VLANs e conexões atrás de NAT/CGNAT) por meio de adjacências diretas e túneis/VPNs, trocando rotas dinamicamente (OSPF, Babel, BGP com suporte a BFD e métricas de latência).

Pilares da arquitetura atual:

1. **Descentralização sobre `kvsync` (sem controlador central único):** o estado cadastral e declarativo da malha converge entre os próprios servidores sobre o protocolo distribuído `kvsync` (envelope LogHub + versões UUIDv7 em nanossegundos), organizado pelos papéis `core`, `edge` e `satellite`.
2. **Manifestos locais declarativos e determinísticos (`/etc/railapp/`):** a configuração de cada subsistema no servidor é materializada em arquivos `.ini` planos (*sectionless*) que produzem estruturas JSON estritas, tipadas e **sem valores `null`** (`""`, `0`, `false`), desacoplando o modelo de dados dos daemons de sincronização e provisionamento no kernel.
3. **Endereçamento e nomenclatura livres de colisão:** identificadores sequenciais (`id` `1`–`999` / `srvid` `"001"`–`"999"`), ordenação canônica de pares (Ponta A `<` Ponta B), interfaces respeitando `IFNAMSIZ` (`<= 15` bytes) e IPAM determinístico em IPv4 (`169.254.0.0/16`) e IPv6 ULA (`fd00:169:254::/48`).

> **Atenção para agentes sobre `./tmp/`:** o diretório `./tmp/` contém scripts, prompts e esquemas SQLite **legados** de um protótipo anterior (época *"CloudRouter"* com controlador HTTP centralizado e prefixo `2001:db8::/32`). **Sempre utilize `./specs/` como única referência normativa vigente.**

---

## 2. Ordem Correta de Leitura (`./specs/`)

As especificações possuem dependência conceitual cumulativa — cada camada referencia tipos, identificadores ou garantias definidos na anterior. Leia **sempre nesta ordem**:

```text
1. ./specs/go-standard.md  → Padrão de desenvolvimento Go, systemd, go-loghub-ident e go-loghub-uuidv7
        │
        ▼
2. ./specs/kvsync.md       → Base de sincronização distribuída, envelope LogHub e UUIDv7
        │
        ▼
3. ./specs/servers.md      → Identidade do servidor (crid, id/srvid, lo4/lo6, role) registrada no kvsync
        │
        ▼
4. ./specs/vlinks.md       → Links virtuais locais IPv4/IPv6 onde cada servidor ancora tráfego externo
        │
        ▼
5. ./specs/tunnels.md      → Enlaces e túneis simétricos (Ponta A ↔ Ponta B) ancorados nos vlinks dos servers
        │
        ▼
6. ./specs/kvmesh.md       → Topologia kvsync por role, descoberta via address, auto-mesh e provisionador MVP
        │
        ▼
7. ./specs/ospf.md         → OSPFv2/OSPFv3 + BFD sobre FRR, custo por latência (ping-pong 3-way) e política anti-loop
```

> **Arquivo local de ambiente de produção (`./specs/cloud-*.md`):** quando presente no workspace local (ignorado pelo Git via `.gitignore`), leia também `./specs/cloud-*.md` antes de compilar, testar ou implantar alterações — ele define os servidores reais do cluster, credenciais/portas de acesso SSH e a política de *deploy* imediato em produção.

### Por que seguir essa ordem?
1. **`go-standard.md` primeiro:** fixa a linguagem exclusiva (Go `>= 1.22`), o ciclo de vida sob `systemd`, a validação obrigatória de `/etc/machine-id` e `/etc/gps-location` no boot e os contratos de `go-loghub-ident` (`MachineID`, `AgentUUID`, `Workspace`) e `go-loghub-uuidv7` (`Level3`) assumidos por todas as demais especificações.
2. **`kvsync.md` em segundo:** estabelece o mecanismo de armazenamento/replicação eventual, a regra de desempate cronológico por UUIDv7 nível 3 (`go-loghub-uuidv7`) e o envelope LogHub usados no ecossistema.
3. **`servers.md` em terceiro:** apoia-se no `kvsync` para explicar como um servidor nasce (`id = 1`) ou se associa (`1..999`), define `crid`, `gps`, `srvid`, `lo4`/`lo6` (e reserva `169.254.252.0/22`) e fixa a regra de ordenação **Ponta A / Ponta B** exigida pelos túneis.
4. **`vlinks.md` em quarto:** descreve os caminhos de rede locais de um servidor (`wan4/6`, `nat4/6`, `dnat4/6`, `loopback4/6`, `lan4/6`), os domínios `network`, `direction`, `trusted`, `group`, expressões de portas e o catálogo base de protocolos permitidos por link.
5. **`tunnels.md` por último:** une dois (ou mais) **servidores** (`servers.md`) através de seus **`vlinks`** (`vlinks.md`), herdando propriedades de ancoragem, validando compatibilidade de NAT/portas/protocolos, calculando `overhead`/`mtu` e derivando o IPAM interno sem colidir com as loopbacks dos servidores.

---

## 3. Índice Detalhado de `./specs/`

### 3.1 [`./specs/go-standard.md`](./specs/go-standard.md) — Padrão Go, `systemd` e bibliotecas LogHub
- **Versão atual:** `0.4`
- **Escopo e conteúdo:**
  - **Linguagem exclusiva e layout:** monorepo Go (`>= 1.22`, `go.mod` na raiz, pacotes em `./pkg/` e todos os programas em subpastas de `./apps/`: `railapp-kvsync`, `railapp-netd`, `railapp-ospf`, `railappctl`), compilação estática `CGO_ENABLED=0` com SQLite em Go puro (`modernc.org/sqlite`).
  - **Compatibilidade com [`go-loghub-ident`](https://github.com/patrickbrandao/go-loghub-ident):** chamada única a `lhident.Initialize()` no início de `main()`, mapeamento de `MachineID()` (`crid`), `AgentUUID()` (campo `from` do envelope LogHub), `AgentName()`, `Hostname()`, `Workspace()` (`railapp`) e isolamento de `DATADIR` por serviço.
  - **Compatibilidade com [`go-loghub-uuidv7`](https://github.com/patrickbrandao/go-loghub-uuidv7):** geração de versões e identificadores de entidades em **`uuidv7.Level3`** (nanossegundos), reutilização concorrente de `uuidv7.NewGenerator()`, validação estrita (`IsValid()`) e consultas de intervalo (`MinAt`, `RangeAt`).
  - **Supervisão obrigatória via `systemd`:** unidades `.service` com `StateDirectory=railapp/<servico>` (garantindo a existência de `DATADIR`), saída no `journald` e `RestartPreventExitStatus` cobrindo os códigos `100`–`114` do `go-loghub-ident`.

---

### 3.2 [`./specs/kvsync.md`](./specs/kvsync.md) — Chaves e valores distribuídos sobre envelope LogHub
- **Versão atual:** `0.4`
- **Escopo e conteúdo:**
  - Modelo de banco de chaves/valores replicado entre pares onde cada mutação é imutável no log e versionada exclusivamente por **UUIDv7 nível 3** (nanossegundos, `github.com/patrickbrandao/go-loghub-uuidv7`).
  - Empacotamento obrigatório nos **9 campos do envelope LogHub** (`uuid`, `from`, `space`, `type = kvsync*`, `level = 9`, `sid`, `step`, `event`, `payload` com `workspace`, `key`, `status`, `value`).
  - Esquema de armazenamento (SQLite e PostgreSQL) separado por *workspace* (tabela de **Log** e tabela de **Chaves vigentes**), tabela global de pares (*peers*) e `base_timestamp`.
  - Regras determinísticas de recebimento, deduplicação por `uuid`, corte de ciclos (`step < 32`) e propagação *broadcast* simétrica.
  - Consulta temporal (`from`, `to`, `last`), cálculo sob demanda de hash SHA-256 para auditoria de sincronia, API HTTP `/v1/ws/{ws}/...`, sincronização em tempo real via WebSocket (`/v1/stream`) e publicação opcional em Redis/Valkey e NATS.

---

### 3.3 [`./specs/servers.md`](./specs/servers.md) — Identificação, cadastro e inventário de servidores
- **Versão atual:** `0.4`
- **Caminhos locais governados:** `/etc/machine-id` (leitura), `/etc/gps-location` (leitura, obrigatório), `/etc/railapp/server.ini` e `/etc/railapp/servers/<srvid>.ini`.
- **Escopo e conteúdo:**
  - **Quatro identificadores do servidor:** `crid` (`^[0-9a-f]{32}$`, extraído exclusivamente de `/etc/machine-id`, sem papel de senha/token), `id` (`1`–`999`, ou `0` antes de associar), `srvid` (`"001"`–`"999"`) e `uuid` (UUIDv7 nível 3 do cadastro).
  - **Posição geográfica obrigatória (`gps`):** `"<latitude>,<longitude>"` em graus decimais, extraída exclusivamente de `/etc/gps-location` (arquivo obrigatório em todo servidor; ausência ou valor inválido impede a inicialização dos serviços, o *bootstrap* e o *join*) e republicada pelo próprio servidor quando divergir do registro no `kvsync`.
  - **Ordenação canônica de par:** Ponta A = menor `id` (`srvidA < srvidB`); Ponta B = maior `id`.
  - **Loopback determinístico (sem máscara CIDR):**
    - `lo4` em `169.254.252.0/22` (`169.254.<252 + id÷256>.<id%256>`), atuando como endereço `/32` de loopback e `router-id` canônico nos protocolos de roteamento;
    - `lo6` em `fd00:169:254:255::/64` (`fd00:169:254:255::<hex(id)>`), atuando como endereço ULA `/128` de loopback.
  - **Papéis na sincronia (`role`):** `"core"`, `"edge"` e `"satellite"` (com leitura tolerante de `"satelite"`), preparando a topologia de conexões do `kvsync` a ser detalhada em `kvmesh.md`.
  - **Propriedades adicionais e esquema JSON (14 campos):** `status` (`"on"`/`"off"`), `name` (*slug*), `hostname` (FQDN), `address` (lista CSV de IPs/DNS alcançáveis para sincronia `kvsync`/`kvmesh`), `description`, `asn` (`0` = BGP desativado; `> 0` = BGP ativo) e `gps`.
  - **Ciclo de registro no `kvsync`:** workspace `"railapp"`, chave `"servers/<srvid>"` (`type = "kvsync.server"`), evento de **inicialização** (`id = 1`, `role = "core"` em base vazia), evento de **associação** (reassociação idempotente por `crid`, menor `id` livre e resolução de corrida otimista), proteção contra clonagem de disco/VM e materialização contínua para `.ini`.

---

### 3.4 [`./specs/vlinks.md`](./specs/vlinks.md) — Manifesto de links virtuais do servidor
- **Versão atual:** `0.3`
- **Caminhos locais governados:** `/etc/railapp/vlinks/<name>.ini`.
- **Escopo e conteúdo:**
  - Declaração individual por combinação de caminho e família IP (IPv4 ou IPv6), onde servidores *dual-stack* declaram dois `vlinks` separados compartilhando o mesmo `group`.
  - **Regras sintáticas `.ini` e tolerância a falhas:** formato plano sem seções, persistência automática de `uuid` (UUIDv7 nível 3) quando ausente, processamento determinístico por ordem lexicográfica de `name`.
  - **10 tipos topológicos (`type`):** `wan4`/`wan6` (público na interface), `loopback4`/`loopback6` (público na loopback), `dnat4`/`dnat6` (NAT 1:1 / DMZ / nuvem), `nat4`/`nat6` (atrás de NAT/CGNAT, impondo `direction = "outbound"` e `endpoint = ""`) e `lan4`/`lan6` (rede local/privada).
  - **23 propriedades obrigatórias no JSON:** `name`, `uuid`, `status`, `type`, `network` (domínio de alcançabilidade mútua), `direction` (`"both"`, `"outbound"`, `"inbound"`), `trusted` (confiança física do enlace), `group` (circuito/provedor de falha compartilhada), `provider`, `description`, `interface`, `mtu`, `bw_up`, `bw_down`, `local` (CIDR), `gateway`, `bind`, `endpoint`, `protocols` e filtros de portas L4 (`udp_sports`, `udp_dports`, `tcp_sports`, `tcp_dports`).
  - **Catálogo de `protocols`:** 38 tokens elementares no total (IPv4, IPv6 e `macsec`), atalhos neutros e macros de grupo (`all`, `none`, `udp`, `tcp`, `sctp`, `ip`, `vpn`, `tunnel`), com suporte a exclusão seletiva (`-wireguard`) e filtragem automática de viabilidade conforme `type` e `gateway`.
  - Critérios objetivos de elegibilidade individual e matriz de compatibilidade de par `(A, B)` entre servidores.

---

### 3.5 [`./specs/tunnels.md`](./specs/tunnels.md) — Manifesto de túneis e enlaces entre servidores
- **Versão atual:** `0.3`
- **Caminhos locais governados:** `/etc/railapp/tunnels/<name>.ini` (permissões restritas `0700`/`0600` por conter segredos criptográficos).
- **Escopo e conteúdo:**
  - **Manifestos simétricos (espelhados):** o mesmo arquivo `.ini` reside identicamente em todos os servidores participantes do túnel, ordenando `a_*` (Ponta A, menor `srvid`) e `b_*` (Ponta B, maior `srvid`), ou listando `members` no modo multicast.
  - **Nomenclatura determinística compatível com `IFNAMSIZ` (`<= 15` bytes):**
    - Ponto-a-ponto (`kind = "p2p"`, 13 chars): `<pfx>-<srvidA><slotA>-<srvidB><slotB>` (onde `slot` `a`–`z` reflete a ordem crescente de `vlink.uuid` por família IP no servidor);
    - Multicast DVS (`kind = "mcast"`, 5 a 12 chars): `<pfx>-<vni>` (`vxm-<vni>` / `vmx-<vni>` em bridge L2).
  - **Catálogo de 38 tipos de enlaces/túneis e prefixos de 3 letras:** adjacências nativas (`direct4/6`), WireGuard (`wge`/`wgx`), GRE/GRETAP (`gre`/`grx`/`gee`/`gex`), IPIP/SIT/ip6tnl (`ipi`/`sit`/`ipx`), VXLAN unicast e multicast (`vxl`/`vxx`/`vxm`/`vmx`), GENEVE (`gnv`/`gnx`), FOU/GUE (`fou`/`fox`/`gue`/`gux`), BareUDP (`bud`/`bux`), EoIP (`eoi`/`eox`), ERSPAN (`ers`/`erx`), IPsec ESP e NAT-T XFRM (`esp`/`esx`/`isn`/`isx`), OpenVPN UDP/TCP (`ovu`/`ovx`/`ovt`/`otx`), L2TPv3 (`l2t`/`l2x`) e MACsec 802.1AE (`mcs`).
  - **Cálculo exato de `overhead` e `mtu`:** fórmulas byte a byte por protocolo/opções/cifra e piso mínimo de MTU (`1280` quando há IPv6 interno, `576` quando somente IPv4).
  - **IPAM determinístico interno (`tunnel_id` `1`–`16127`):**
    - IPv4 `/30` sobre `169.254.0.0/16` (preservando `169.254.252.0/22` para `servers.md`);
    - IPv6 ULA `/126` sobre `fd00:169:254::/64`;
    - IPv6 *link-local* `/64` sobre `fe80::169:254:<hex(tunnel_id)>:1..2/64`.
  - **Sinalizadores de roteamento por túnel:** booleanos `ospfv2` (padrão `true`), `ospfv3` (padrão `true`) e `bgp` (padrão `false`), restringidos automaticamente conforme `kind` e capacidade IP interna.
  - **65 propriedades no JSON raiz + objeto `params`** tipado por família de protocolo, regras de elegibilidade operacional, validação cruzada contra `/etc/railapp/vlinks/`, prevenção de colisão de portas/VNIs/`xfrm_if_id` e semântica de `trusted_path` e `group`.

---

### 3.6 [`./specs/kvmesh.md`](./specs/kvmesh.md) — Orquestração `kvmesh`, *auto-mesh* e provisionador Linux MVP
- **Versão atual:** `0.2`
- **Escopo e conteúdo:**
  - Porta padrão TCP `48100` (HTTP/WS aberto na fase v1; endurecimento criptográfico do transporte previsto para fase futura).
  - Regras de topologia por `role` (`core` full-mesh com iniciação pelo menor `srvid`, `edge` → `core`, `satellite` → até `5` `edge` com fallback para `core`) usando `server.address`.
  - Convenção de chaves no workspace `"railapp"` (`servers/<srvid>`, `vlinks/<srvid>/<name>`, `tunnels/<name>`) e materialização atômica em `/etc/railapp/`.
  - Planejador *auto-mesh* Fase 1 (`discover-vlinks` + geração automática `direct*`/`wireguard*`) e provisionador Linux MVP (`railapp-netd` para loopbacks `lo4`/`lo6` e túneis nativos via `netlink`/`wgctrl`).

---

### 3.7 [`./specs/ospf.md`](./specs/ospf.md) — Roteamento dinâmico OSPFv2/OSPFv3 por latência unidirecional e política anti-loop
- **Versão atual:** `0.3`
- **Caminhos locais governados:** `/etc/railapp/ospf.ini` (opcional, *zero-config*), `/run/railapp/ospf-state.json` e configuração gerenciada do FRRouting (`/etc/frr/`).
- **Escopo e conteúdo:**
  - **Fórmula determinística de custo OSPF:** `clamp(floor(lat_us * 256 / 1000), 1, 65534)` (`1 ms = 256` pontos), reservando `65535` (RFC 6987 *Max-Metric*) para *cold-start*, falha consecutiva de sondas e manutenção (`overload`).
  - **Sondagem *ping-pong* 3-way unidirecional (UDP `48101` c/ `SO_BINDTODEVICE`):** pacotes de `72` bytes (`PING` → `PONG` → `ACK`) com 4 timestamps separando `TX` e `RX` sobre `RTT_mono` líquido e guarda de sanidade NTP (`adjtimex` com fallback automático para `RTT_mono / 2`).
  - **Coleta a cada `15s`, média das menores amostras e histerese:** micro-rajadas de `3` sondas, janela deslizante de `8` ciclos (`2 min`), média das `3` menores latências e histerese de `5%` (mínimo `4` pontos) com atualização cirúrgica via `vtysh`.
  - **OSPFv2 + OSPFv3 + BFD sobre FRR (`railapp-ospf`):** área única `0.0.0.0`, `router-id = server.lo4`, modo `point-to-point` nos túneis encapsulados e perfil BFD `300ms × 3` (`~0,9s`).
  - **Política estrita de rotas e dupla barreira anti-loop de *underlay*:** permite exclusivamente rotas naturais OSPF, loopbacks (`lo4/32`, `lo6/128`) e redes privadas conectadas em `10.128.0.0/9` (`metric-type 1`); proíbe explicitamente na exportação e na FIB (`zebra`) todas as sub-redes e IPs de links (`address`, `local`, `bind`, `endpoint`, `gateway`).

---

### 3.8 `./specs/cloud-*.md` — Ambiente de produção *(local, ignorado no Git)*
- **Caminho local:** `./specs/cloud-*.md` *(listado em `.gitignore`; não participa do versionamento Git).*
- **Escopo e conteúdo:** inventário do ambiente de produção do operador (servidores, acesso SSH e política de *deploy*). Mantido apenas localmente: **NÃO** versionar.

---

## 4. Especificações Planejadas (Fase 2+) e Fronteiras de Escopo

Ao evoluir ou consultar este repositório, observe as fronteiras reservadas para especificações subsequentes em `./specs/`:

- **BGP e Babel *(planejado)*:** provisionamento de BGP (ativado quando `server.asn > 0` e/ou `tunnel.bgp == true`, usando `server.lo4` como `router-id`), Babel e políticas de compartilhamento de faixas adicionais de *workloads*.
- **Segurança de transporte `kvsync`/`kvmesh` *(planejado)*:** mTLS/TLS obrigatório e gestão de credenciais do cluster após estabilização funcional da v1.

---

## 5. Convenções Gerais para Edição de Especificações

1. **Idioma e vocabulário normativo:** português técnico claro, utilizando os termos **DEVE**, **NÃO DEVE**, **PODE** e **RECOMENDA-SE** em maiúsculas e negrito.
2. **Esquemas JSON estritos e previsíveis:** nunca usar `null` nos objetos de manifesto (usar `""` para strings ausentes, `0` para inteiros neutros e `false` para booleanos), mantendo sempre o conjunto completo de chaves em todos os itens de uma coleção.
3. **Tolerância a falhas na leitura de `.ini`:** erros em linhas individuais ou valores inválidos devem gerar registro no log e recair para o valor padrão especificado, sem descartar o arquivo inteiro (exceto quando o próprio nome do arquivo violar a gramática estrutural).
4. **Identificadores temporais:** todo `uuid` de entidade ou versão `kvsync` utiliza UUIDv7 nível 3 em minúsculas conforme `github.com/patrickbrandao/go-loghub-uuidv7`, e endereços IPv6 seguem sempre a forma canônica da RFC 5952.
