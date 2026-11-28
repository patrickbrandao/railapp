# tunnels — Manifesto de túneis e enlaces entre servidores

> Especificação do diretório de configuração, da nomenclatura determinística, do formato `.ini` espelhado, do catálogo de protocolos e overheads, do endereçamento interno (IPAM), das regras de carregamento e da representação JSON.
> Versão do documento: **0.3** · Data: 2026-11-28
>
> Este documento especifica a declaração e validação dos túneis e enlaces ancorados sobre `vlinks` (`./specs/vlinks.md`) entre servidores identificados conforme `./specs/servers.md`, incluindo os sinalizadores declarativos de roteamento dinâmico (`ospfv2`, `ospfv3`, `bgp`) consumidos por `./specs/ospf.md` e especificações futuras. Não trata da implementação do daemon de provisionamento nem dos motores de roteamento dinâmico.

As palavras **DEVE**, **NÃO DEVE**, **PODE** e **RECOMENDA-SE** têm o sentido
normativo usual: DEVE é obrigatório, PODE é opcional, RECOMENDA-SE é o
caminho preferido salvo motivo contrário.

---

## 1. Objetivo

O manifesto de `tunnels` declara os **enlaces lógicos e túneis de rede** entre
servidores da malha RailApp, sempre ancorados nos links virtuais (`vlinks`) de
cada servidor participante:

- Contempla tanto **adjacências diretas sem encapsulamento** (`direct4` e
  `direct6` sobre redes locais `lan4`/`lan6`), quanto **túneis ponto-a-ponto
  encapsulados** em camada 2 ou camada 3 (com ou sem criptografia) e **switches
  virtuais distribuídos por multicast** (`vxlan-mcast4` e `vxlan-mcast6` em
  modo bridge L2).
- Cada arquivo em `/etc/railapp/tunnels/<name>.ini` é **simétrico (espelhado)**
  e **autossuficiente**: possui exatamente o mesmo nome e o mesmo conteúdo em
  todos os servidores que participam do túnel, declarando os dados da **Ponta A**
  (menor `srvid`) e da **Ponta B** (maior `srvid`), ou a relação de membros no
  modo multicast.
- O formato é **declarativo e neutro** quanto à origem: atende igualmente a
  túneis gerados por planejadores automáticos de malha e a túneis declarados
  manualmente pelo administrador.
- O carregamento do diretório `/etc/railapp/tunnels/` produz um único objeto
  JSON indexado pelo `name` de cada túnel, com todas as propriedades
  resolvidas deterministicamente.

### 1.1 Fora do escopo

Este padrão **não** descreve e **não** define:

- **Protocolos de roteamento dinâmico e detecção de falhas.** Configuração de
  OSPFv2, OSPFv3, Babel, BGP, BFD, custos dinâmicos e redistribuição de rotas
  sobre as interfaces resultantes pertencem a especificação separada.
- **Algoritmo de geração automática de malha (*auto-mesh*).** A política que
  decide quais pares de servidores conectar ou qual protocolo escolher pertence
  ao planejador/controlador; este documento define o formato do artefato
  resultante e suas regras de validade.
- **Transporte e sincronização distribuída.** A replicação dos registros entre
  servidores (por exemplo, sobre `./specs/kvsync.md` ou API de controlador) é
  desacoplada deste manifesto.
- **Execução de comandos no sistema operacional e medição ativa (*beacon*).**
  Declarar um arquivo em `/etc/railapp/tunnels/` não cria interfaces, bridges,
  estados XFRM, processos OpenVPN nem chaves no kernel; cabe ao subsistema
  provisionador consumir o JSON validado e reconciliar o estado do Linux.

---

## 2. Conceitos

| Termo | Definição |
|---|---|
| **`tunnel`** | Declaração simétrica de um enlace direto, túnel ponto-a-ponto encapsulado ou segmento VXLAN multicast ancorado em `vlinks` de servidores distintos. |
| **Nome do `tunnel` (`name`)** | Identificador único do túnel e nome da interface virtual correspondente no Linux (`<= 15` bytes ASCII), derivado exclusivamente do nome do arquivo `.ini`. |
| **UUID do `tunnel` (`uuid`)** | Identificador global único (UUIDv7 nível 3) do registro do túnel, preservado durante toda a sua existência. |
| **Modalidade (`kind`)** | Topologia estrutural do registro: `"p2p"` (enlace de duas pontas A ↔ B) ou `"mcast"` (segmento multiponto VXLAN multicast em bridge L2). |
| **Código do servidor (`srvid`)** | String decimal fixa de 3 dígitos com zeros à esquerda (`"001"` a `"999"`) derivada do `id` sequencial do servidor (`./specs/servers.md`). |
| **Letra de *slot* (`slot`)** | Letra minúscula de `"a"` a `"z"` que identifica deterministicamente a posição do `vlink` dentro da mesma família IP (`*4` ou `*6`) no servidor, ordenada do menor para o maior `vlink.uuid`. |
| **Ponta A / Ponta B** | Ordenação canônica obrigatória em enlaces `"p2p"`: a **Ponta A** é sempre o servidor de menor `id` (`a_srvid < b_srvid`) e a **Ponta B** o de maior `id`. |
| **ID numérico de IPAM (`tunnel_id`)** | Inteiro de `1` a `16127` usado na fórmula determinística de endereçamento interno IPv4 (`/30`), IPv6 (`/126`) e IPv6 *link-local* (`/64`) dos túneis `"p2p"` encapsulados (preservando `169.254.252.0/22` para `servers.md`). |
| **Teto de MTU do caminho (`path_mtu`)** | Menor `mtu` entre os `vlinks` ancorados no túnel ($\min(A.\text{mtu}, B.\text{mtu})$), antes do desconto do encapsulamento. |
| **Overhead (`overhead`)** | Total exato de bytes adicionados por todos os cabeçalhos externos de encapsulamento e criptografia do protocolo configurado. |
| **Caminho confiável (`trusted_path`)** | Verdadeiro somente quando todos os `vlinks` ancorados no túnel declaram `trusted == true`. |

---

## 3. Diretório, permissões e nomenclatura

### 3.1 Diretório e permissões de segurança

1. Os arquivos de declaração **DEVEM** residir no diretório
   `/etc/railapp/tunnels/`.
2. Se `/etc/railapp/tunnels/` não existir ou estiver vazio, o carregamento
   **DEVE** retornar um objeto JSON vazio (`{}`), sem erro.
3. Como os arquivos `.ini` espelhados contêm chaves criptográficas privadas e
   segredos compartilhados (seção 6.5), o diretório `/etc/railapp/tunnels/`
   **DEVE** possuir permissão `0700` (`rwx------`) e cada arquivo `.ini`
   **DEVE** possuir permissão `0600` (`rw-------`), ambos pertencentes a `root`.
   Caso o carregador detecte permissões acessíveis a grupo ou outros
   (`mode & 0077 != 0`), **DEVE** emitir alerta de segurança no log.
4. O carregador **DEVE** inspecionar apenas arquivos regulares (ou *symlinks*
   que apontem para arquivos regulares) cujo nome termine exatamente em `.ini`
   (sensível a maiúsculas) e **não** comece com `.`. Subdiretórios e demais
   arquivos (ex.: `.bak`, `.disabled`, `.swp`, `.tmp.ini`) **DEVEM** ser
   ignorados silenciosamente.
5. Para determinismo, os arquivos válidos **DEVEM** ser processados em ordem
   lexicográfica crescente de `name` (bytes ASCII).

### 3.2 Ordem dos `vlinks` e letra de *slot* (`a`–`z`)

Em cada servidor, a letra de desempate (`slot`) de um `vlink` é determinada
pelas regras abaixo:

1. Consideram-se **todos** os `vlinks` inventariados no servidor pertencentes à
   **mesma família IP** (`4` para tipos terminados em `4`; `6` para tipos
   terminados em `6`), incluindo aqueles com `status == "off"` (para que a
   desativação administrativa temporária de um `vlink` jamais altere a letra
   dos demais).
2. Os `vlinks` daquela família IP são ordenados em **ordem crescente de
   `vlink.uuid`** (comparação canônica de 36 caracteres ASCII minúsculos /
   16 bytes do UUIDv7; em caso anômalo de empate de UUID, desempata-se por
   `vlink.name` crescente).
3. Atribui-se a letra minúscula sequencial correspondente à posição baseada em
   zero (`0` → `"a"`, `1` → `"b"`, `2` → `"c"`, …, `25` → `"z"`), suportando
   até **26 `vlinks` IPv4 e 26 `vlinks` IPv6** por servidor.
4. A letra `a`–`z` **DEVE** estar **sempre presente** em ambas as pontas do
   nome do túnel, mesmo quando o servidor possuir apenas um único `vlink`.
   Como novos `vlinks` criados no futuro recebem UUIDv7 cronologicamente
   maiores, o primeiro link permanece `"a"` e novos links recebem `"b"`, `"c"`,
   etc., sem jamais renomear interfaces ou arquivos de túneis já existentes.

### 3.3 Nomenclatura de enlaces ponto-a-ponto (`kind == "p2p"`)

Para todos os 36 tipos ponto-a-ponto (seção 4.1), o nome base do arquivo (sem
`.ini`) **DEVE** obedecer estritamente ao padrão de **13 caracteres ASCII**:

```
<pfx>-<srvidA><slotA>-<srvidB><slotB>
```

Expressão regular estrutural (compatível com Go RE2):

```
^(lan|lax|wge|wgx|gre|grx|gee|gex|ipi|ipx|sit|vxl|vxx|gnv|gnx|fou|fox|gue|gux|bud|bux|eoi|eox|ers|erx|esp|esx|isn|isx|ovu|ovx|ovt|otx|l2t|l2x|mcs)-(?:00[1-9]|0[1-9][0-9]|[1-9][0-9]{2})[a-z]-(?:00[1-9]|0[1-9][0-9]|[1-9][0-9]{2})[a-z]$
```

Regras adicionais obrigatórias sobre o nome `"p2p"`:

1. **Ordenação canônica anti-duplicidade (`srvidA < srvidB`):** o valor numérico
   de `<srvidA>` **DEVE** ser estritamente menor que `<srvidB>`. Um arquivo com
   `srvidA >= srvidB` (ex.: `wge-002a-001a.ini` ou `wge-001a-001b.ini`) **DEVE**
   ser ignorado pelo carregador com notificação de erro no log.
2. **Espelhamento entre servidores:** tanto o servidor `srvidA` quanto o
   servidor `srvidB` utilizam exatamente o mesmo arquivo
   `/etc/railapp/tunnels/<name>.ini` (por exemplo, `wge-001a-002b.ini`).

### 3.4 Nomenclatura de enlaces multiponto multicast (`kind == "mcast"`)

Para os tipos `vxlan-mcast4` (`vxm`) e `vxlan-mcast6` (`vmx`), o nome base do
arquivo (sem `.ini`) **DEVE** obedecer ao padrão de **5 a 12 caracteres ASCII**:

```
<pfx>-<vni>
```

Expressão regular estrutural:

```
^(vxm|vmx)-[1-9][0-9]{0,7}$
```

Onde `<vni>` é o identificador decimal do segmento VXLAN (sem zeros à esquerda)
no intervalo válido de 24 bits: `1 <= vni <= 16777215`. Um arquivo cujo `<vni>`
exceda `16777215` **DEVE** ser ignorado pelo carregador com notificação no log.

### 3.5 Limite `IFNAMSIZ` (15 bytes) e interface de rede no Linux

1. O kernel Linux limita nomes de interfaces de rede a **15 caracteres ASCII**
   (`IFNAMSIZ - 1 = 15`). Todos os nomes gerados pelas seções 3.3 (13
   caracteres) e 3.4 (5 a 12 caracteres) respeitam nativamente esse limite.
2. Para todos os tipos **exceto** `direct4` (`lan`) e `direct6` (`lax`),
   `name` **É** exatamente o nome da interface virtual criada no sistema
   operacional em cada servidor participante (ex.: `wge-001a-002a`,
   `grx-001a-003b`, `vxm-100123`).
3. Para `direct4` (`lan`) e `direct6` (`lax`), `name` (ex.: `lan-001a-002a`)
   identifica apenas o registro do enlace direto no manifesto e no JSON; **não**
   se cria interface virtual no kernel, operando-se diretamente sobre
   `a_interface` no servidor A e `b_interface` no servidor B.

---

## 4. Catálogo normativo de tipos (`type`), prefixos e overheads

### 4.1 Tabela de tipos de túnel e prefixos exclusivos

Existem exatamente **38 valores válidos** de `type`, mapeados bijetivamente
(1:1) em prefixos exclusivos de 3 letras (onde variantes IPv6 terminam em `x`):

| Prefixo (`prefix`) | `type` | `kind` | Família externa (`family`) | Camada (`layer`) | Criptografado (`encrypted`) | Passa em `nat4`/`nat6`? | Portas L4 | Famílias internas suportadas | Overhead base (bytes) | MTU em caminho 1500 |
|---|---|---|---|---|---|---|---|---|---|---|
| `lan` | `direct4` | `p2p` | `4` | `native` | `false` | **Não** *(só `lan4`)* | Não | IPv4 | `0` | `1500` |
| `lax` | `direct6` | `p2p` | `6` | `native` | `false` | **Não** *(só `lan6`)* | Não | IPv6 | `0` | `1500` |
| `wge` | `wireguard4` | `p2p` | `4` | `l3` | `true` | **Sim** *(roaming)* | UDP | IPv4 + IPv6 | `60` | `1440` |
| `wgx` | `wireguard6` | `p2p` | `6` | `l3` | `true` | **Sim** *(roaming)* | UDP | IPv4 + IPv6 | `80` | `1420` |
| `gre` | `gre4` | `p2p` | `4` | `l3` | `false` | **Não** | Não | IPv4 + IPv6 | `24` *(+4 c/ `gre_key` = `28`)* | `1476` *(`1472` c/ key)* |
| `grx` | `gre6` | `p2p` | `6` | `l3` | `false` | **Não** | Não | IPv4 + IPv6 | `52` *(+4 c/ `gre_key` = `56`)* | `1448` *(`1444` c/ key)* |
| `gee` | `gretap4` | `p2p` | `4` | `l2` | `false` | **Não** | Não | IPv4 + IPv6 *(ETH)* | `38` *(+4 c/ `gre_key` = `42`)* | `1462` *(`1458` c/ key)* |
| `gex` | `gretap6` | `p2p` | `6` | `l2` | `false` | **Não** | Não | IPv4 + IPv6 *(ETH)* | `66` *(+4 c/ `gre_key` = `70`)* | `1434` *(`1430` c/ key)* |
| `ipi` | `ipip4` | `p2p` | `4` | `l3` | `false` | **Não** | Não | **Somente IPv4** | `20` | `1480` |
| `ipx` | `ip6tnl` | `p2p` | `6` | `l3` | `false` | **Não** | Não | IPv4 + IPv6 *(conforme `mode`)* | `48` *(`40` s/ `encaplimit`)* | `1452` *(`1460`)* |
| `sit` | `sit4` | `p2p` | `4` | `l3` | `false` | **Não** | Não | IPv4 + IPv6 *(em `mode=any`)* | `20` | `1480` |
| `vxl` | `vxlan4` | `p2p` | `4` | `l2` | `false` | **Não** *(sem roaming)* | UDP (`dstport`) | IPv4 + IPv6 *(ETH)* | `50` | `1450` |
| `vxx` | `vxlan6` | `p2p` | `6` | `l2` | `false` | **Não** *(sem roaming)* | UDP (`dstport`) | IPv4 + IPv6 *(ETH)* | `70` | `1430` |
| `vxm` | `vxlan-mcast4` | `mcast` | `4` | `l2` | `false` | **Não** *(só `lan4`)* | UDP (`dstport`) | Bridge L2 *(ETH)* | `50` | `1450` |
| `vmx` | `vxlan-mcast6` | `mcast` | `6` | `l2` | `false` | **Não** *(só `lan6`)* | UDP (`dstport`) | Bridge L2 *(ETH)* | `70` | `1430` |
| `gnv` | `geneve4` | `p2p` | `4` | `l2` | `false` | **Não** *(sem roaming)* | UDP (`dstport`) | IPv4 + IPv6 *(ETH)* | `50` *(+ `opts_len`)* | `1450` |
| `gnx` | `geneve6` | `p2p` | `6` | `l2` | `false` | **Não** *(sem roaming)* | UDP (`dstport`) | IPv4 + IPv6 *(ETH)* | `70` *(+ `opts_len`)* | `1430` |
| `fou` | `fou4` | `p2p` | `4` | `l3` ou `l2` | `false` | **Não** *(sem roaming)* | UDP | Conforme `fou_proto` | `28` a `58` *(seção 4.2)* | `1472` a `1442` |
| `fox` | `fou6` | `p2p` | `6` | `l3` ou `l2` | `false` | **Não** *(sem roaming)* | UDP | Conforme `fou_proto` | `48` a `86` *(seção 4.2)* | `1452` a `1414` |
| `gue` | `gue4` | `p2p` | `4` | `l3` ou `l2` | `false` | **Não** *(sem roaming)* | UDP | Conforme `fou_proto` | `32` a `62` *(seção 4.2)* | `1468` a `1438` |
| `gux` | `gue6` | `p2p` | `6` | `l3` ou `l2` | `false` | **Não** *(sem roaming)* | UDP | Conforme `fou_proto` | `52` a `90` *(seção 4.2)* | `1448` a `1410` |
| `bud` | `bareudp4` | `p2p` | `4` | `l3` | `false` | **Não** *(sem roaming)* | UDP (`dstport`) | IPv4 + IPv6 *(`multiprotocol`)* | `28` | `1472` |
| `bux` | `bareudp6` | `p2p` | `6` | `l3` | `false` | **Não** *(sem roaming)* | UDP (`dstport`) | IPv4 + IPv6 *(`multiprotocol`)* | `48` | `1452` |
| `eoi` | `eoip4` | `p2p` | `4` | `l2` | `false` | **Não** | Não | IPv4 + IPv6 *(ETH)* | `42` | `1458` |
| `eox` | `eoip6` | `p2p` | `6` | `l2` | `false` | **Não** | Não | IPv4 + IPv6 *(ETH)* | `70` | `1430` |
| `ers` | `erspan4` | `p2p` | `4` | `l2` | `false` | **Não** | Não | IPv4 + IPv6 *(ETH)* | `54` *(v1)* / `58` *(v2)* | `1446` / `1442` |
| `erx` | `erspan6` | `p2p` | `6` | `l2` | `false` | **Não** | Não | IPv4 + IPv6 *(ETH)* | `82` *(v1)* / `86` *(v2)* | `1418` / `1414` |
| `esp` | `esp4` | `p2p` | `4` | `l3` | `true` | **Não** | Não | IPv4 + IPv6 *(XFRM)* | `56` *(AEAD)* / `76` *(CBC)* | `1444` / `1424` |
| `esx` | `esp6` | `p2p` | `6` | `l3` | `true` | **Não** | Não | IPv4 + IPv6 *(XFRM)* | `76` *(AEAD)* / `96` *(CBC)* | `1424` / `1404` |
| `isn` | `ipsec-natt4` | `p2p` | `4` | `l3` | `true` | **Sim** *(IKEv2/NAT-T)* | UDP | IPv4 + IPv6 *(XFRM)* | `64` *(AEAD)* / `84` *(CBC)* | `1436` / `1416` |
| `isx` | `ipsec-natt6` | `p2p` | `6` | `l3` | `true` | **Sim** *(IKEv2/NAT-T)* | UDP | IPv4 + IPv6 *(XFRM)* | `84` *(AEAD)* / `104` *(CBC)* | `1416` / `1396` |
| `ovu` | `openvpn-udp4` | `p2p` | `4` | `l3` | `true` | **Sim** *(sessão)* | UDP | IPv4 + IPv6 *(TUN/DCO)* | `56` *(AEAD)* | `1444` |
| `ovx` | `openvpn-udp6` | `p2p` | `6` | `l3` | `true` | **Sim** *(sessão)* | UDP | IPv4 + IPv6 *(TUN/DCO)* | `76` *(AEAD)* | `1424` |
| `ovt` | `openvpn-tcp4` | `p2p` | `4` | `l3` | `true` | **Sim** *(sessão)* | TCP | IPv4 + IPv6 *(TUN/DCO)* | `80` *(AEAD)* | `1420` |
| `otx` | `openvpn-tcp6` | `p2p` | `6` | `l3` | `true` | **Sim** *(sessão)* | TCP | IPv4 + IPv6 *(TUN/DCO)* | `100` *(AEAD)* | `1400` |
| `l2t` | `l2tp4` | `p2p` | `4` | `l2` | `false` | **Sim** *(UDP)* | UDP | IPv4 + IPv6 *(ETH)* | `54` *(+ cookie 0/4/8)* | `1446` |
| `l2x` | `l2tp6` | `p2p` | `6` | `l2` | `false` | **Sim** *(UDP)* | UDP | IPv4 + IPv6 *(ETH)* | `74` *(+ cookie 0/4/8)* | `1426` |
| `mcs` | `macsec` | `p2p` | `4` ou `6` | `l2` | `true` | **Não** *(L2 puro)* | Não | IPv4 + IPv6 *(802.1AE)* | `32` *(`24` s/ `send_sci`)* | `1468` *(`1476`)* |

> **Correspondência exata com `./specs/vlinks.md`:** todos os 36 valores de
> `type` encapsulados acima possuem exatamente o mesmo identificador dos
> tokens elementares da seção 5.7.1 de `./specs/vlinks.md` (nota: `sctp4`/`sctp6`
> existem em `vlinks.md` apenas como protocolo de transporte de camada 4, não
> constituindo tipo de interface de túnel neste manifesto).

### 4.2 Cálculo determinístico de `overhead` e `mtu`

Dado o teto de MTU do caminho subjacente (`path_mtu`):

- Em túneis `"p2p"`: $\text{path\_mtu} = \min(a\_\text{mtu}, b\_\text{mtu})$.
- Em túneis `"mcast"`: $\text{path\_mtu}$ é declarado em `path_mtu` no `.ini`
  (correspondente ao menor `mtu` entre os `vlinks` participantes; padrão `1500`).

O `overhead` exato em bytes **DEVE** ser calculado como:

1. **`direct4` / `direct6`:** `0`.
2. **`ipip4` / `sit4`:** `20` (cabeçalho IPv4 externo).
3. **`ip6tnl`:** `48` quando `encaplimit >= 0` (IPv6 `40` + Destination Option
   Encap Limit `8`, padrão Linux), ou `40` quando `encaplimit == -1` (`none`).
4. **`gre4` / `gre6` / `gretap4` / `gretap6`:**
   - Base: `24` (`gre4`), `52` (`gre6`, ou `44` se `encaplimit == -1`), `38`
     (`gretap4`: `20 + 4 + 14` ETH), `66` (`gretap6`: `40 + 8 + 4 + 14` ETH, ou
     `58` se `encaplimit == -1`);
   - Soma `+4` se `gre_key > 0`;
   - Soma `+4` se `gre_csum == true`;
   - Soma `+4` se `gre_seq == true`.
5. **`erspan4` / `erspan6`:**
   - Base (inclui IPv4 `20` ou IPv6+DestOpt `48`, GRE c/ key+seq `12` e ETH
     `14`): `54` em `erspan4` com `erspan_ver == 1` (`+8` ERSPAN Type II) ou
     `58` com `erspan_ver == 2` (`+12` ERSPAN Type III); em `erspan6`, `82`
     (`erspan_ver == 1`) ou `86` (`erspan_ver == 2`), subtraindo `8` bytes em
     ambas as versões (`74` e `78`) quando `encaplimit == -1`.
6. **`eoip4` / `eoip6`:** `42` em `eoip4` (IPv4 `20` + GRE-EoIP `8` + ETH `14`);
   `70` em `eoip6` (IPv6 `40` + DestOpt `8` + GRE-EoIP `8` + ETH `14`), ou `62`
   quando `encaplimit == -1`.
7. **`vxlan4` / `vxlan-mcast4`:** `50` (IPv4 `20` + UDP `8` + VXLAN `8` + ETH `14`).
8. **`vxlan6` / `vxlan-mcast6`:** `70` (IPv6 `40` + UDP `8` + VXLAN `8` + ETH `14`).
9. **`geneve4` / `geneve6`:** `50 + geneve_opts_len` em `geneve4`;
   `70 + geneve_opts_len` em `geneve6` (onde `geneve_opts_len` é múltiplo de `4`
   entre `0` e `252`, padrão `0`).
10. **`fou4` / `fou6` / `gue4` / `gue6`:**
    - Transporte externo:
      - `fou4`: `28` (`20` IPv4 + `8` UDP);
      - `gue4`: `32` (`20` IPv4 + `8` UDP + `4` GUE);
      - `fou6`: `56` (`40` IPv6 + `8` DestOpt + `8` UDP, ou `48` se `encaplimit == -1`);
      - `gue6`: `60` (`40` IPv6 + `8` DestOpt + `8` UDP + `4` GUE, ou `52` se `encaplimit == -1`).
    - Acréscimo do protocolo interno (`fou_proto`):
      - `"ipip"` ou `"sit"` / `"ip6tnl"`: `+0` (camada `l3`);
      - `"gre"`: `+4` base (`+4` se `gre_key > 0`, `+4` se `gre_csum`, `+4` se `gre_seq`; camada `l3`);
      - `"gretap"`: `+18` base (`4` GRE + `14` ETH, mais `+4` se `gre_key > 0`, `+4` se `gre_csum`, `+4` se `gre_seq`; camada `l2`).
11. **`bareudp4` / `bareudp6`:** `28` em `bareudp4`; `48` em `bareudp6`.
12. **`wireguard4` / `wireguard6`:** `60` em `wireguard4` (`20` IPv4 + `8` UDP +
    `16` WG + `16` Poly1305); `80` em `wireguard6` (`40` IPv6 + `8` UDP + `32` WG).
13. **`esp4` / `esp6` / `ipsec-natt4` / `ipsec-natt6`:**
    - Cifras AEAD (`"aes-256-gcm"`, `"aes-128-gcm"`, `"chacha20-poly1305"`):
      `56` (`esp4`), `76` (`esp6`), `64` (`ipsec-natt4`), `84` (`ipsec-natt6`);
    - Cifras CBC (`"aes-256-cbc-sha256"`): soma `+20` bytes sobre o valor AEAD
      correspondente (`76`, `96`, `84`, `104`).
14. **`openvpn-udp4` / `openvpn-udp6` / `openvpn-tcp4` / `openvpn-tcp6`:**
    - Data Channel v2 AEAD: `56` (`openvpn-udp4`), `76` (`openvpn-udp6`),
      `80` (`openvpn-tcp4`, inclui TCP c/ RFC 7323 timestamps + framing `2` bytes),
      `100` (`openvpn-tcp6`).
15. **`l2tp4` / `l2tp6`:**
    - Base (IP + UDP `8` + L2TPv3 `4` + Session `4` + L2Sublayer `4` + ETH `14`):
      `54` em `l2tp4` e `74` em `l2tp6`, acrescido de $\max(\text{cookie\_bytes}(A), \text{cookie\_bytes}(B)) \in \{0, 4, 8\}$.
16. **`macsec`:** `32` quando `send_sci == true` (`16` SecTAG c/ SCI + `16` ICV
    GCM-AES, padrão Linux), ou `24` quando `send_sci == false`.

**Resolução de `mtu` e piso mínimo obrigatório:**

- O teto máximo sem fragmentação externa do túnel é
  $\text{mtu\_max} = \min(9216, \text{path\_mtu} - \text{overhead})$.
- O piso mínimo da interface resultante (`mtu_min`) depende das famílias IP que
  trafegam **dentro** do túnel:
  - **`1280` bytes (RFC 8200):** sempre que o túnel transportar IPv6 interno
    (`a_ipv6 != ""` ou `a_llv6 != ""`), quando `type == "direct6"`, ou quando
    `kind == "mcast"` (bridge L2);
  - **`576` bytes:** exclusivamente quando o túnel transportar apenas IPv4
    interno (ex.: `direct4`, `ipip4`, `fou4` com `fou_proto="ipip"`, `bareudp*`
    com `multiprotocol == false`, ou túnel configurado sem IPv6 interno).
- Se `mtu` estiver omitido ou igual a `0` no `.ini`, assume $\text{mtu\_max}$.
- Se `mtu` for declarado explicitamente no `.ini` com valor inteiro no intervalo
  `[mtu_min, mtu_max]`, o valor declarado é mantido; se for `< mtu_min` ou
  `> mtu_max` (quando `mtu_max >= mtu_min`), o carregador **DEVE** notificar no
  log e substituir por $\text{mtu\_max}$.
- **Caso degenerado ($\text{mtu\_max} < \text{mtu\_min}$):** se o `path_mtu` for
  tão reduzido que `path_mtu - overhead` fique abaixo de `mtu_min` (por exemplo,
  aninhar `vxlan6` de 70 bytes sobre um link de `1280` bytes resultando em
  `1210 < 1280`), o carregador registra `mtu = max(0, mtu_max)`, emite erro no
  log e o túnel torna-se **operacionalmente inapto** (seção 9.2).
  *(Nota técnica: no kernel Linux, reduzir o MTU de uma interface abaixo de
  `1280` remove automaticamente todos os endereços IPv6, inclusive `fe80::`,
  desativando a pilha IPv6 naquela interface.)*

---

## 5. Formato do arquivo `.ini`

Cada arquivo `/etc/railapp/tunnels/<name>.ini` descreve **um único `tunnel`**
em formato plano (*sectionless*), codificado em UTF-8, seguindo exatamente as
mesmas regras sintáticas de `./specs/vlinks.md`:

```ini
# Tunel WireGuard IPv4: Servidor 001 (nat4) <-> Servidor 002 (wan4)
uuid=019e9b40-1000-7a11-8b22-001122334455
status=on
tunnel_id=1
description=Enlace CGNAT filial SP para matriz SP

a_crid=60c0ffeec0ffeec0ffeec0ffeec0ffee
a_vlink=eth0-v4
a_vlink_uuid=019e9af0-1000-7000-8000-000000000001
a_vlink_type=nat4
a_group=fibra-isp
a_interface=eth0
a_mtu=1500
a_bw_up=250
a_bw_down=500
a_local=192.168.15.10/24
a_gateway=192.168.15.1

b_crid=a0c0ffeec0ffeec0ffeec0ffeec0ffee
b_vlink=ens192-v4
b_vlink_uuid=019e9ace-a992-79d2-9460-e33944a68428
b_vlink_type=wan4
b_group=isp-principal
b_interface=ens192
b_mtu=1500
b_bw_up=1000
b_bw_down=1000
b_local=198.18.7.2/30
b_gateway=198.18.7.1
b_port=51820

a_privkey=WBe3lwkChz2kWhIYl2/7TDCvH081vq5UHbzXlcJ29VA=
a_pubkey=J1eQKNoXOGH8dKNmDpqbo/zNXgFZcIi+k0atnz8WgRc=
b_privkey=IGoeH0b3aXRsKG6CfKNlP+w82I4mFgJ3nCyeRC1Qh20=
b_pubkey=Qo/S1nlTW8ye9Lq1IQn4mkHTYD31dTEiA2x+jzDyRgA=
psk=qxakHWyngxvIGXUe8Q+wY8BKYI8gO9dp74r6bVpPALU=
```

Regras sintáticas:

1. **Sem cabeçalhos de seção:** linhas iniciadas por `[` **DEVEM** ser ignoradas
   com notificação no log, prosseguindo-se a leitura.
2. **Quebras de linha:** `\n` (LF) e `\r\n` (CRLF) **DEVEM** ser aceitos.
3. **Linhas em branco e comentários:** linhas vazias ou cujo primeiro caractere
   não-branco seja `#` ou `;` **DEVEM** ser ignoradas. Não existem comentários
   *inline* após `=`.
4. **Declaração `variavel=valor`:** dividida no **primeiro** caractere `=` (isto
   é essencial para chaves em Base64 terminadas em `=`, como `psk=...=`):
   - Espaços e tabulações nas extremidades de `variavel` e `valor` **DEVEM** ser
     removidos (*trim*);
   - Um par externo correspondente de aspas duplas (`"..."`) ou simples
     (`'...'`) em `valor` **DEVE** ser removido;
   - Linhas sem `=` ou com caracteres de controle (`U+0000`–`U+001F` e `U+007F`)
     **DEVEM** ser ignoradas e notificadas no log.
5. **Nomes de variáveis:** sempre em minúsculas (`^[a-z][a-z0-9_]*$`). Variáveis
   desconhecidas, não aplicáveis ao `type` do arquivo ou derivadas apenas de
   leitura (`name`, `kind`, `prefix`, `family`, `layer`, `encrypted`,
   `overhead`, `a_srvid`, `a_slot`, `b_srvid`, `b_slot`, bem como `trusted_path`
   quando `kind == "p2p"`) **DEVEM** ser ignoradas com notificação no log caso
   divirjam do valor derivado (ou silenciosamente aceitas caso coincidam com
   `type`). Em `kind == "mcast"`, `trusted_path` **PODE** ser declarado no `.ini`.
6. **Chaves repetidas:** prevalece a última ocorrência válida, com notificação
   de duplicidade no log.

---

## 6. Propriedades do `tunnel`

Todo objeto `tunnel` no JSON possui **exatamente 65 propriedades na raiz** (64
campos escalares + 1 objeto `params` tipado conforme o protocolo da seção 6.5).
Nenhum campo assume `null` no JSON: strings não aplicáveis usam `""`, inteiros
usam `0` e booleanos usam `false`.

### 6.1 Resumo das 65 propriedades de raiz

| Propriedade | Tipo JSON | Origem / Padrão | Resumo |
|---|---|---|---|
| `name` | `string` | *(nome do arquivo)* | Nome do túnel e da interface virtual (`<= 15` bytes). |
| `uuid` | `string` | *(UUIDv7 gerado)* | Identificador global único UUIDv7 nível 3 do túnel. |
| `status` | `string` | `"on"` | Estado administrativo: `"on"` ou `"off"`. |
| `kind` | `string` | *(derivado de `name`)* | `"p2p"` (duas pontas) ou `"mcast"` (DVS multicast). |
| `prefix` | `string` | *(derivado de `name`)* | Prefixo de 3 letras do tipo de túnel (seção 4.1). |
| `type` | `string` | *(derivado de `prefix`)* | Tipo canônico do túnel (38 valores da seção 4.1). |
| `family` | `number` (int) | `4` ou `6` | Família IP do transporte externo (`4` ou `6`). |
| `layer` | `string` | `"native"`, `"l2"` ou `"l3"` | Camada transportada pelo enlace/encapsulamento. |
| `encrypted` | `boolean` | *(derivado de `type`)* | `true` se o protocolo cifra e autentica os pacotes. |
| `trusted_path` | `boolean` | *(calculado)* | `true` se todos os `vlinks` ancorados forem `trusted`. |
| `network` | `string` | `"internet"` ou `"lan"` | Domínio `network` compartilhado pelos `vlinks`. |
| `description` | `string` | `""` | Descrição livre em linha única (`0` a `255` bytes). |
| `tunnel_id` | `number` (int) | `0` | ID numérico (`1`–`16127`) para cálculo de IPAM em `"p2p"`. |
| `path_mtu` | `number` (int) | `1500` *(ou `min`)* | Teto de MTU do caminho subjacente em bytes. |
| `overhead` | `number` (int) | *(calculado)* | Bytes de cabeçalho externo descontados pelo protocolo. |
| `mtu` | `number` (int) | `path_mtu - overhead` | MTU efetivo da interface do túnel em bytes. |
| `ttl` | `number` (int) | *(padrão por `type`)* | TTL / Hop Limit externo dos pacotes encapsulados (`0`–`255`). |
| `df` | `string` | `"unset"` | Política Don't Fragment externa: `"unset"`, `"set"`, `"clear"`, `"inherit"`. |
| `keepalive` | `number` (int) | `0` ou `15` | Intervalo de keepalive em segundos (`0` = desativado). |
| `ospfv2` | `boolean` | `true` *(se IPv4 em `"p2p"`)* | Ativa adjacência OSPFv2 (IPv4) sobre o túnel (`./specs/ospf.md`). |
| `ospfv3` | `boolean` | `true` *(se IPv6 em `"p2p"`)* | Ativa adjacência OSPFv3 (IPv6) sobre o túnel (`./specs/ospf.md`). |
| `bgp` | `boolean` | `false` | Ativa sessão BGP direta sobre o túnel (reservado para especificação futura). |
| `a_srvid` / `b_srvid` | `string` | *(de `name` ou `""`)* | Código de 3 dígitos do servidor A / B (`"001"`–`"999"`). |
| `a_slot` / `b_slot` | `string` | *(de `name` ou `""`)* | Letra de ordem do `vlink` em A / B (`"a"`–`"z"`). |
| `a_crid` / `b_crid` | `string` | `""` | Identificador único de máquina do servidor A / B. |
| `a_vlink` / `b_vlink` | `string` | `""` | Nome local do `vlink` ancorado em A / B. |
| `a_vlink_uuid` / `b_vlink_uuid` | `string` | `""` | UUIDv7 do `vlink` ancorado em A / B. |
| `a_vlink_type` / `b_vlink_type` | `string` | *(inferido)* | Propriedade `type` do `vlink` em A / B (`wan4`, `nat4`, etc.). |
| `a_direction` / `b_direction` | `string` | `"both"` ou `"outbound"` | Direção permitida do `vlink` em A / B. |
| `a_trusted` / `b_trusted` | `boolean` | `false` | Flag `trusted` do `vlink` em A / B. |
| `a_group` / `b_group` | `string` | `"default"` | Grupo de risco/circuito físico do `vlink` em A / B. |
| `a_interface` / `b_interface` | `string` | `""` | Interface de saída no SO do `vlink` em A / B. |
| `a_mtu` / `b_mtu` | `number` (int) | `1500` *(ou `0` em `mcast`)* | MTU do `vlink` ancorado em A / B. |
| `a_bw_up` / `b_bw_up` | `number` (int) | `0` | Upload nominal em Mbps do `vlink` em A / B. |
| `a_bw_down` / `b_bw_down` | `number` (int) | `0` | Download nominal em Mbps do `vlink` em A / B. |
| `a_local` / `b_local` | `string` | `""` | Endereço CIDR `local` do `vlink` em A / B. |
| `a_gateway` / `b_gateway` | `string` | `""` | Endereço `gateway` do `vlink` em A / B. |
| `a_bind` / `b_bind` | `string` | *(IP de `local` ou `""`)* | Endereço local de *bind* do `vlink` em A / B. |
| `a_endpoint` / `b_endpoint` | `string` | *(`bind` ou `""`)* | Endereço externo alcançável do `vlink` em A / B. |
| `a_port` / `b_port` | `number` (int) | *(padrão por `type`)* | Porta L4 local (UDP ou TCP) usada na ponta A / B (`0`–`65535`). |
| `a_ipv4` / `b_ipv4` | `string` | *(IPAM de `tunnel_id`)* | Endereço IPv4 CIDR da interface do túnel em A / B. |
| `a_ipv6` / `b_ipv6` | `string` | *(IPAM de `tunnel_id`)* | Endereço IPv6 CIDR da interface do túnel em A / B. |
| `a_llv6` / `b_llv6` | `string` | *(IPAM de `tunnel_id`)* | Endereço IPv6 *link-local* (`/64`) da interface em A / B. |
| `params` | `object` | *(por categoria)* | Objeto com os parâmetros específicos do protocolo (seção 6.5). |

> Em túneis `"mcast"` (`vxlan-mcast4` e `vxlan-mcast6`), todas as 42
> propriedades `a_*` e `b_*` permanecem presentes na raiz do JSON com seus
> valores neutros (`""` para strings, `0` para inteiros e `false` para
> booleanos), mantendo esquema raiz idêntico para todos os itens da coleção.

---

### 6.2 Propriedades gerais, transporte externo e ciclo de vida

#### `uuid`
- **Formato e geração:** idêntico a `./specs/vlinks.md` seção 5.2 — UUIDv7
  canônico de 36 caracteres em minúsculas, gerado em **nível 3** com
  `github.com/patrickbrandao/go-loghub-uuidv7` (`uuidv7.Generate(uuidv7.Level3)`).
- Se omitido ou inválido no `.ini`, o carregador **DEVE** gerar um novo UUIDv7
  nível 3, registrar no log e, se possuir permissão de escrita, persistir
  `uuid=<novo-uuid>` no arquivo `.ini` mantendo permissão `0600`.

#### `status`
- `"on"` (padrão) ou `"off"` (*case-insensitive* no `.ini`, minúsculas no JSON).

#### `family`
- Inteiro `4` ou `6`. Derivado diretamente de `type` para todos os 37 tipos com
  família fixa; para `macsec` (`mcs`), assume `6` se `a_vlink_type == "lan6"`
  (ou se `a_local` bruto for CIDR IPv6), e `4` caso contrário (`lan4`).

#### `network`
- **Formato:** `^[a-z0-9][a-z0-9._-]{0,62}$`.
- **Padrão quando omitido ou inválido:**
  - `"lan"` quando `type` for `direct4`, `direct6`, `macsec`, `vxlan-mcast4`,
    `vxlan-mcast6`, ou quando `a_vlink_type` for `lan4`/`lan6`;
  - `"internet"` nos demais casos.

#### `ttl`
- **Formato:** inteiro de `0` a `255`.
- **Padrão quando omitido ou inválido:**
  - `1` para `vxlan-mcast4` e `vxlan-mcast6` quando `mcast_group` pertencer a
    faixa *link-local* (`224.0.0.0/24` ou `ff02::/16`, `ff12::/16`, `ff32::/16`),
    ou `64` para grupos multicast roteáveis;
  - `64` para túneis stateless de kernel (`ipip4`, `ip6tnl`, `sit4`, `gre*`,
    `gretap*`, `erspan*`, `eoip*`, `vxlan4/6`, `geneve4/6`, `fou*`, `gue*`,
    `bareudp*`, `l2tp*`);
  - `0` (gerenciado automaticamente pelo socket/pilha) para `direct*`, `macsec`,
    `wireguard*`, `esp*`, `ipsec-natt*` e `openvpn-*`.

#### `df`
- **Valores válidos:** `"unset"`, `"set"`, `"clear"`, `"inherit"`
  (*case-insensitive* no `.ini`, minúsculas no JSON).
- **Padrão:** `"unset"`.
- **Semântica:** controla o bit *Don't Fragment* e descoberta de PMTU no pacote
  externo de túneis stateless IPv4 (`ip link ... nopmtudisc` / `pmtudisc` /
  `ignore-df` / `df`):
  - `"unset"`: comportamento padrão do driver no kernel Linux;
  - `"set"`: ativa PMTUD estrito no cabeçalho externo (`pmtudisc` / `df set`);
  - `"clear"`: desativa PMTUD externo (`nopmtudisc` / `df clear` / `ignore-df`),
    permitindo fragmentação externa caso ocorra queda abrupta de MTU no trânsito;
  - `"inherit"`: copia o bit DF do pacote IPv4 interno para o externo.

#### `keepalive`
- **Formato:** inteiro de `0` a `3600` (segundos).
- **Aplicabilidade:** suportado nativamente por `wireguard*`
  (`persistent-keepalive`), `openvpn-*` (`--keepalive`), `ipsec-natt*` (NAT-T
  keepalive / DPD), `l2tp*` e `gre4` (GRE keepalive). Para os demais tipos, se
  omitido assume `0`.
- **Padrão e imposição em NAT (`p2p`):**
  - Se qualquer ponta possuir `vlink_type` em `{"nat4", "nat6"}`: `keepalive`
    **DEVE** ser `>= 1`; se omitido, inválido ou declarado como `0` no `.ini`, o
    carregador impõe **`15`** (notificando no log caso `0` tenha sido escrito);
  - Se qualquer ponta possuir `vlink_type` em `{"dnat4", "dnat6"}` ou
    `direction != "both"` em protocolo que suporte keepalive: se omitido assume
    **`15`** (mas aceita `0` se declarado explicitamente);
  - Nos demais casos: padrão **`0`**.

#### `ospfv2`, `ospfv3` e `bgp`
- **Valores aceitos no `.ini`:** `true`, `false`, `on`, `off`, `1`, `0`
  (*case-insensitive*).
- **Representação no JSON:** booleano nativo (`true` ou `false`).
- **Padrões quando omitidos ou inválidos:**
  - `ospfv2`: **`true`** (OSPFv2 sempre ativo por padrão nos túneis com suporte IPv4);
  - `ospfv3`: **`true`** (OSPFv3 sempre ativo por padrão nos túneis com suporte IPv6);
  - `bgp`: **`false`** (desativado por padrão; reservado para especificação futura de BGP).
- **Restrições automáticas por modalidade e capacidade interna de endereçamento:**
  - Quando `kind == "mcast"` (`vxlan-mcast4` e `vxlan-mcast6`, que operam em
    bridge L2 sem IPs de túnel): `ospfv2`, `ospfv3` e `bgp` **DEVEM** ser
    forçadamente `false` (notificando no log caso um valor verdadeiro tenha sido
    declarado no `.ini`);
  - Quando `kind == "p2p"` e o túnel não possui endereçamento interno IPv4
    resolvido (`a_ipv4 == ""` ou `b_ipv4 == ""`, como em `direct6` ou protocolos
    exclusivamente IPv6 internos da seção 6.4.3): `ospfv2` **DEVE** ser
    forçadamente `false` (notificando no log caso `true` tenha sido declarado);
  - Quando `kind == "p2p"` e o túnel não possui endereçamento interno IPv6
    resolvido (`(a_ipv6 == "" || b_ipv6 == "") && (a_llv6 == "" || b_llv6 == "")`,
    como em `direct4`, `ipip4` ou protocolos exclusivamente IPv4 internos da
    seção 6.4.3): `ospfv3` **DEVE** ser forçadamente `false` (notificando no log
    caso `true` tenha sido declarado);
  - Quando `kind == "p2p"` e nenhum endereçamento interno IPv4 ou IPv6 estiver
    presente, `bgp` também é forçadamente `false`.
- **Semântica operacional em `direct4` e `direct6` (`./specs/ospf.md` seção 7.2.3):**
  embora `direct4` resolva `ospfv2 = true` e `direct6` resolva `ospfv3 = true`
  por padrão no manifesto, o daemon `railapp-ospf` suprime a ativação OSPF na
  interface física caso o mesmo `vlink` local ou remoto também ancore qualquer
  túnel encapsulado ativo (`layer != "native"`), prevenindo recursão sobre o
  *underlay*.

---

### 6.3 Propriedades espelhadas de ancoragem das pontas (`a_*` e `b_*`)

Em todo túnel `"p2p"`, os campos `a_*` (Ponta A, menor `srvid`) e `b_*` (Ponta
B, maior `srvid`) seguem exatamente as mesmas regras de tipos e derivação de
`./specs/vlinks.md` (seções 5.3 a 5.6) para a família `family` do túnel:

1. **`a_srvid`, `a_slot`, `b_srvid`, `b_slot`:** extraídos exclusivamente do
   nome do arquivo `<pfx>-<srvidA><slotA>-<srvidB><slotB>.ini`.
2. **`a_crid` e `b_crid`:** identificador de máquina de 128 bits com 32 dígitos
   hexadecimais minúsculos sem hifens (`^[0-9a-f]{32}$`, conforme
   `./specs/servers.md` seção 3.1) ou `""`. Na leitura do `.ini`, letras
   maiúsculas são convertidas para minúsculas e eventuais hifens de formatação
   `8-4-4-4-12` são removidos caso resultem em 32 dígitos hexadecimais válidos.
3. **`a_vlink` e `b_vlink`:** nome do `vlink` (`^[a-z][a-z0-9-]{0,62}$`) ou `""`.
4. **`a_vlink_uuid` e `b_vlink_uuid`:** UUIDv7 canônico em minúsculas ou `""`
   (diferente de `tunnel.uuid`, um `vlink_uuid` ausente **não** é gerado pelo
   carregador de túneis, permanecendo `""`).
5. **`a_vlink_type` e `b_vlink_type`:** validados contra os 5 tipos da família
   `family` (`wanF`, `loopbackF`, `dnatF`, `natF`, `lanF`, onde `F = family`).
   Padrão quando omitido ou inválido:
   - `"lanF"` quando `type` for `directF` ou `macsec`;
   - `"wanF"` para os demais tipos.
6. **`a_direction` e `b_direction`:** `"both"`, `"outbound"` ou `"inbound"`.
   Imposição idêntica a `vlinks.md`: se `vlink_type` for `nat4` ou `nat6`,
   força `"outbound"` (notificando no log se outro valor foi informado); padrão
   `"outbound"` para `nat*` e `"both"` para os demais.
7. **`a_trusted` e `b_trusted`:** booleano (`false` por padrão). Em `"p2p"`,
   `trusted_path = a_trusted && b_trusted`; em `"mcast"`, `trusted_path` pode
   ser declarado no `.ini` (padrão `false`).
8. **`a_group` e `b_group`:** `^[a-z0-9][a-z0-9_-]{0,62}$`, padrão `"default"`
   (em `"mcast"`, `""`).
9. **`a_interface` e `b_interface`:** `^[A-Za-z0-9._:-]{1,15}$` ou `""`.
10. **`a_mtu` e `b_mtu`:** inteiro `[576, 9216]` para `family == 4` e
    `[1280, 9216]` para `family == 6`; padrão `1500` em `"p2p"` e `0` em
    `"mcast"`.
11. **`a_bw_up`, `a_bw_down`, `b_bw_up`, `b_bw_down`:** inteiro `0` a
    `10000000` (Mbps), padrão `0`.
12. **`a_local`, `a_gateway`, `a_bind`, `a_endpoint` (e `b_*` equivalentes):**
    validados contra a família `family` exatamente pela mesma ordem e regras de
    herança de `./specs/vlinks.md` seção 5.6:
    - `local`: CIDR `<ip>/<prefixo>` obrigatório (ou `""`);
    - `gateway`: IP puro sem máscara (ou `""`);
    - `bind`: IP puro sem máscara; se omitido, assume `""` em `loopbackF` ou o
      IP de `local` nos demais tipos;
    - `endpoint`: IP puro sem máscara; forçado a `""` em `natF`; se omitido,
      assume `""` quando `direction == "outbound"` ou `vlink_type == "dnatF"`,
      ou assume `bind` nos demais tipos.
13. **`a_port` e `b_port`:** inteiro `0` a `65535`:
    - Para protocolos sem portas L4 (`direct*`, `ipip4`, `ip6tnl`, `sit4`,
      `gre*`, `gretap*`, `erspan*`, `eoip*`, `esp*`, `macsec`) e `"mcast"`:
      forçados a `0` (notificando se informado valor `!= 0`);
    - Para `vxlan4` e `vxlan6`: padrão `4789` em ambas as pontas (`dstport` UDP
      onde cada lado escuta);
    - Para `geneve4` e `geneve6`: padrão `6081` em ambas as pontas (`dstport`);
    - Para `bareudp4` e `bareudp6`: padrão `6635` em ambas as pontas (`dstport`,
      RFC 7510 MPLS-in-UDP / uso comum BareUDP, customizável);
    - Para `ipsec-natt4` e `ipsec-natt6`: padrão `4500` na ponta receptora (ou
      `0` na ponta `nat4`/`nat6`);
    - Para `wireguard*`, `fou*`, `gue*`, `openvpn-*`, `l2tp*`: padrão `0` (exige
      porta explícita `1`–`65535` nas pontas receptoras para elegibilidade
      operacional na seção 9.2; pontas iniciadoras puras `nat*`/`outbound` ou
      clientes TCP podem usar `0` para porta efêmera quando `*_sports == ""`).

---

### 6.4 Endereçamento interno das interfaces (IPAM determinístico e overrides)

Todos os túneis `"p2p"` encapsulados (tanto de camada 3 quanto de camada 2
ponto-a-ponto, como `vxlan4/6`, `gretap4/6`, `geneve4/6`, `eoip4/6`,
`erspan4/6`, `l2tp4/6` e `macsec`) operam como enlaces roteados entre a Ponta A
e a Ponta B e recebem endereçamento IP interno.

#### 6.4.1 Propriedade `tunnel_id`

- **Faixa válida:** inteiro de `0` a `16127` (`0` = sem cálculo automático por
  ID; `1` a `16127` = ativo).
- A faixa `16128` a `16383` (correspondente ao bloco `169.254.252.0/22`) é
  **reservada exclusivamente** para os endereços de *loopback* dos até 999
  servidores (`./specs/servers.md` seção 4.1). Valores `>= 16128` ou negativos
  **DEVEM** ser rejeitados com notificação no log, assumindo `0`.
- Para `direct4`, `direct6`, `vxlan-mcast4` e `vxlan-mcast6`, `tunnel_id` é
  forçadamente `0`.

#### 6.4.2 Fórmulas de derivação automática a partir de `tunnel_id` (`1 <= tunnel_id <= 16127`)

Seja $T = \text{tunnel\_id}$ e $H$ a representação hexadecimal minúscula sem
zeros à esquerda de $T$ (como $1 \le T \le 16127 < 65535$, $H$ cabe sempre em
**um único hexteto IPv6 de 16 bits**, de `1` a `3eff`, em conformidade com a
RFC 5952):

1. **Par IPv4 privado `/30` sobre `169.254.0.0/16`:**
   - Inteiros de 16 bits finais: $V_A = (T \ll 2) \mid 1$ (final binário `01`
     para a Ponta A) e $V_B = (T \ll 2) \mid 2$ (final binário `10` para a
     Ponta B);
   - Terceiro octeto: $O_3 = \lfloor V / 256 \rfloor$; quarto octeto:
     $O_4 = V \bmod 256$;
   - `a_ipv4` = `"169.254.<O3_A>.<O4_A>/30"`
   - `b_ipv4` = `"169.254.<O3_B>.<O4_B>/30"`
   - Exemplo ($T = 1$): `a_ipv4 = "169.254.0.5/30"`, `b_ipv4 = "169.254.0.6/30"`.
   - Exemplo ($T = 64$): `a_ipv4 = "169.254.1.1/30"`, `b_ipv4 = "169.254.1.2/30"`.

2. **Par IPv6 ULA `/126` sobre `fd00:169:254::/64`:**
   - `a_ipv6` = `"fd00:169:254::<H>:1/126"`
   - `b_ipv6` = `"fd00:169:254::<H>:2/126"`
   - Exemplo ($T = 1 \Rightarrow H = \text{"1"}$):
     `a_ipv6 = "fd00:169:254::1:1/126"`, `b_ipv6 = "fd00:169:254::1:2/126"`.
   - Exemplo ($T = 42 \Rightarrow H = \text{"2a"}$):
     `a_ipv6 = "fd00:169:254::2a:1/126"`, `b_ipv6 = "fd00:169:254::2a:2/126"`.

3. **Par IPv6 *link-local* `/64` sobre `fe80::/64`:**
   - `a_llv6` = `"fe80::169:254:<H>:1/64"`
   - `b_llv6` = `"fe80::169:254:<H>:2/64"`
   - Exemplo ($T = 1$): `a_llv6 = "fe80::169:254:1:1/64"`,
     `b_llv6 = "fe80::169:254:1:2/64"`.
   - *(No provisionamento Linux, RECOMENDA-SE definir
     `net.ipv6.conf.<name>.addr_gen_mode=1` antes de subir a interface para que
     apenas o `llv6` determinístico seja atribuído.)*

#### 6.4.3 Restrições por capacidade interna do protocolo e overrides manuais

1. **Protocolos exclusivamente IPv4 internos** (`ipip4`, `ip6tnl` com
   `mode == "ipip6"`, `sit4` com `mode == "ipip"`, `fou*`/`gue*` com
   `fou_proto == "ipip"`, `bareudp*` com `multiprotocol == false` e
   `ethertype == "ipv4"`): **NÃO** transportam pacotes IPv6; portanto, `a_ipv6`,
   `b_ipv6`, `a_llv6` e `b_llv6` **DEVEM** ser forçadamente `""` (notificando no
   log se valores não vazios tiverem sido declarados).
2. **Protocolos exclusivamente IPv6 internos** (`ip6tnl` com `mode == "ip6ip6"`,
   `fou*`/`gue*` com `fou_proto == "sit"` ou `"ip6tnl"`, `bareudp*` com
   `multiprotocol == false` e `ethertype == "ipv6"`): **NÃO** transportam IPv4;
   portanto, `a_ipv4` e `b_ipv4` **DEVEM** ser forçadamente `""`.
3. **Enlaces diretos (`direct4` e `direct6`):**
   - Em `direct4`: se omitidos, `a_ipv4` assume `a_local` e `b_ipv4` assume
     `b_local`; `a_ipv6`, `b_ipv6`, `a_llv6` e `b_llv6` permanecem `""`.
   - Em `direct6`: se omitidos, `a_ipv6` assume `a_local` e `b_ipv6` assume
     `b_local`; `a_ipv4` e `b_ipv4` são forçadamente `""`; `a_llv6` e `b_llv6`
     aceitam CIDR `fe80::/10` opcional (padrão `""`).
4. **Segmentos multicast (`vxlan-mcast4` e `vxlan-mcast6`):** operam
   exclusivamente em bridge L2; todos os seis campos `a_ipv4`, `b_ipv4`,
   `a_ipv6`, `b_ipv6`, `a_llv6` e `b_llv6` são forçadamente `""`.
5. **Override manual em túneis `"p2p"` encapsulados:** quando `a_ipv4`,
   `b_ipv4`, `a_ipv6`, `b_ipv6`, `a_llv6` ou `b_llv6` forem declarados
   explicitamente no `.ini` com sintaxe CIDR válida da respectiva família (e
   dentro de `fe80::/10` no caso de `*_llv6`), o valor declarado prevalece sobre
   a fórmula de `tunnel_id` (normalizado canonicamente conforme RFC 5952). Se
   `tunnel_id == 0` e não houver override manual, o respectivo campo permanece
   `""`.

---

### 6.5 Parâmetros específicos por protocolo (`.ini` → objeto `params`)

No arquivo `.ini`, os parâmetros específicos são escritos como chaves planas
normais (`variavel=valor`). No JSON resultante, eles são agrupados dentro do
objeto `"params"`, cujo esquema exato depende da categoria do `type` do túnel:

#### Categoria A — Sem parâmetros extras (`direct4`, `direct6`, `ipip4`)
- `params`: `{}` (objeto vazio).

#### Categoria B — Túneis IPv6 / SIT (`sit4`, `ip6tnl`)
| Chave `.ini` / `params` | Tipo | Valores / Padrão | Descrição |
|---|---|---|---|
| `mode` | `string` | `"any"` (padrão), `"ipip"` *(só `sit4`)*, `"ipip6"` / `"ip6ip6"` *(só `ip6tnl`)* | Modo de filtragem de família interna do driver. |
| `encaplimit` | `number` | `4` (padrão em `ip6tnl`, `-1` a `255`; `-1` = `none`); fixo `0` em `sit4` | Limite de encapsulamento IPv6 RFC 2473 (`-1` omite os 8 bytes de DestOpt). |

#### Categoria C — Família GRE (`gre4`, `gre6`, `gretap4`, `gretap6`)
| Chave `.ini` / `params` | Tipo | Valores / Padrão | Descrição |
|---|---|---|---|
| `gre_key` | `number` | `0` a `4294967295`; padrão: `tunnel_id` *(se `> 0`, senão `0`; `0` desativa key)* | Identificador `key` de 32 bits no cabeçalho GRE (`+4` bytes quando `> 0`). |
| `gre_csum` | `boolean` | `false` (padrão) | Ativa checksum GRE em transmissão/recepção (`+4` bytes). |
| `gre_seq` | `boolean` | `false` (padrão) | Ativa numeração de sequência GRE (`+4` bytes). |
| `encaplimit` | `number` | `4` em `gre6`/`gretap6` (`-1` a `255`); `0` em `gre4`/`gretap4` | Limite de encapsulamento IPv6 DestOpt. |

#### Categoria D — ERSPAN (`erspan4`, `erspan6`)
| Chave `.ini` / `params` | Tipo | Valores / Padrão | Descrição |
|---|---|---|---|
| `gre_key` | `number` | `1` a `4294967295`; padrão: `tunnel_id` *(se `> 0`, senão `1`)* | Chave GRE obrigatória da sessão ERSPAN. |
| `erspan_ver` | `number` | `1` (padrão, Type II) ou `2` (Type III) | Versão do cabeçalho ERSPAN. |
| `erspan_idx` | `number` | `0` a `1048575`; padrão `0` | Índice de 20 bits usado em `erspan_ver == 1`. |
| `erspan_dir` | `string` | `"ingress"` (padrão) ou `"egress"` | Campo `dir` exigido quando `erspan_ver == 2`. |
| `erspan_hwid` | `number` | `0` a `63`; padrão `0` | Hardware ID de 6 bits usado em `erspan_ver == 2`. |
| `encaplimit` | `number` | `4` em `erspan6` (`-1` a `255`); `0` em `erspan4` | Limite de encapsulamento IPv6 DestOpt. |

#### Categoria E — EoIP (`eoip4`, `eoip6`)
| Chave `.ini` / `params` | Tipo | Valores / Padrão | Descrição |
|---|---|---|---|
| `eoip_id` | `number` | `0` a `65535`; padrão: `tunnel_id` *(se `<= 65535`, senão `0`)* | Tunnel ID de 16 bits do protocolo EoIP. |
| `encaplimit` | `number` | `4` em `eoip6` (`-1` a `255`); `0` em `eoip4` | Limite de encapsulamento IPv6 DestOpt. |

#### Categoria F — VXLAN e GENEVE Unicast (`vxlan4`, `vxlan6`, `geneve4`, `geneve6`)
| Chave `.ini` / `params` | Tipo | Valores / Padrão | Descrição |
|---|---|---|---|
| `vni` | `number` | `1` a `16777215`; padrão: `tunnel_id` *(se `> 0`, senão `0`)* | Identificador de rede virtual de 24 bits (`id`). |
| `learning` | `boolean` | `true` em `vxlan*`; `false` fixo em `geneve*` | Aprendizado dinâmico de MAC na FDB da interface. |
| `udp_csum` | `boolean` | `true` em `*6` (RFC 8200), `false` em `*4` | Checksum UDP externo (`udpcsum` / `udp6zerocsum*`). |
| `geneve_opts_len` | `number` | `0` a `252` (múltiplo de `4`); padrão `0` *(fixo `0` em `vxlan*`)* | Reserva de bytes para opções TLV variáveis GENEVE no cálculo de `overhead`. |

#### Categoria G — VXLAN Multicast / DVS (`vxlan-mcast4`, `vxlan-mcast6`)
| Chave `.ini` / `params` | Tipo | Valores / Padrão | Descrição |
|---|---|---|---|
| `vni` | `number` | Extraído do nome do arquivo `<pfx>-<vni>` (`1`–`16777215`) | Identificador VNI único do switch virtual distribuído. |
| `mcast_group` | `string` | IP multicast válido (`224.0.0.0/4` em `*4`; `ff00::/8` em `*6`), padrão `""` | Endereço IP do grupo multicast (IGMP / MLD). |
| `dstport` | `number` | `1` a `65535`; padrão `4789` | Porta UDP de destino/escuta de todos os VTEPs membros. |
| `bridge` | `string` | `^[A-Za-z0-9._-]{1,15}$`; padrão `"br-<vni>"` | Nome da interface bridge L2 no Linux onde a interface VXLAN é escravizada. |
| `learning` | `boolean` | `true` (padrão) | Aprendizado FDB dinâmico (fase *unicast sobre unicast* do DVS). |
| `udp_csum` | `boolean` | `true` em `*6`, `false` em `*4` | Checksum UDP externo. |
| `members` | `string` | CSV ordenado sem duplicatas de tokens `<srvid><slot>` (`^(?:00[1-9]\|0[1-9][0-9]\|[1-9][0-9]{2})[a-z]$`), padrão `""` | Lista canônica dos servidores/`vlinks` participantes do grupo multicast (ex.: `"001a,002a,005b"`). |

#### Categoria H — FOU e GUE (`fou4`, `fou6`, `gue4`, `gue6`)
| Chave `.ini` / `params` | Tipo | Valores / Padrão | Descrição |
|---|---|---|---|
| `fou_proto` | `string` | `"gre"` (padrão), `"gretap"`, `"ipip"` *(só `*4`)*, `"sit"` *(só `*4`)*, `"ip6tnl"` *(só `*6`)* | Protocolo interno encapsulado dentro do túnel UDP. |
| `gre_key` | `number` | `0` a `4294967295`; padrão: `tunnel_id` se `fou_proto` for `"gre"`/`"gretap"`, senão `0` | Chave GRE interna quando `fou_proto` é `"gre"` ou `"gretap"`. |
| `gre_csum` | `boolean` | `false` (padrão; forçado `false` fora de `"gre"`/`"gretap"`) | Checksum GRE interno. |
| `gre_seq` | `boolean` | `false` (padrão; forçado `false` fora de `"gre"`/`"gretap"`) | Sequência GRE interna. |
| `auto_sport` | `boolean` | `true` (padrão) | Quando `true`, usa `encap-sport auto` (hash ECMP) na transmissão, escutando em `a_port`/`b_port`. |
| `encaplimit` | `number` | `4` em `fou6`/`gue6` (`-1` a `255`); `0` em `fou4`/`gue4` | Limite de encapsulamento IPv6 DestOpt interno. |

#### Categoria I — BareUDP (`bareudp4`, `bareudp6`)
| Chave `.ini` / `params` | Tipo | Valores / Padrão | Descrição |
|---|---|---|---|
| `ethertype` | `string` | `"ipv4"` (padrão) ou `"ipv6"` | EtherType primário configurado no módulo `bareudp`. |
| `multiprotocol` | `boolean` | `true` (padrão quando `ethertype == "ipv4"`; `false` quando `"ipv6"`) | Permite transportar simultaneamente IPv4 e IPv6 no mesmo túnel BareUDP. |

#### Categoria J — L2TPv3 Unmanaged sobre UDP (`l2tp4`, `l2tp6`)
| Chave `.ini` / `params` | Tipo | Valores / Padrão | Descrição |
|---|---|---|---|
| `a_l2tp_tid` / `b_l2tp_tid` | `number` | `1` a `4294967295`; padrão: `tunnel_id` *(se `> 0`, senão `0`)* | Tunnel ID local e peer no comando `ip l2tp add tunnel`. |
| `a_l2tp_sid` / `b_l2tp_sid` | `number` | `1` a `4294967295`; padrão: `tunnel_id` *(se `> 0`, senão `0`)* | Session ID local e peer no comando `ip l2tp add session`. |
| `a_l2tp_cookie` / `b_l2tp_cookie` | `string` | `""` (padrão), ou 8 hex (`4` bytes) ou 16 hex (`8` bytes) em minúsculas | Cookie opcional L2TPv3 de sessão. |

#### Categoria K — WireGuard (`wireguard4`, `wireguard6`)
| Chave `.ini` / `params` | Tipo | Valores / Padrão | Descrição |
|---|---|---|---|
| `a_privkey` | `string` | Chave Base64 de 44 caracteres (32 bytes Curve25519) ou `""` | Chave privada WireGuard da Ponta A. |
| `a_pubkey` | `string` | Chave Base64 de 44 caracteres (32 bytes Curve25519) ou `""` | Chave pública WireGuard da Ponta A. |
| `b_privkey` | `string` | Chave Base64 de 44 caracteres (32 bytes Curve25519) ou `""` | Chave privada WireGuard da Ponta B. |
| `b_pubkey` | `string` | Chave Base64 de 44 caracteres (32 bytes Curve25519) ou `""` | Chave pública WireGuard da Ponta B. |
| `psk` | `string` | Chave Base64 de 44 caracteres (32 bytes `wg genpsk`) ou `""` (padrão `""`) | Chave pré-compartilhada opcional (*preshared-key*) comum às duas pontas. |

*(Validação de Base64 de 32 bytes: `^[A-Za-z0-9+/]{43}=$` decodificando exatamente 32 bytes. Nota de replicação v1: os arquivos espelhados contendo `a_privkey` e `b_privkey` podem ser replicados via `kvsync` nesta fase conforme `./specs/kvmesh.md`, sendo o fechamento criptográfico do transporte reservado para fase futura.)*

#### Categoria L — IPsec XFRM (`esp4`, `esp6`, `ipsec-natt4`, `ipsec-natt6`)
| Chave `.ini` / `params` | Tipo | Valores / Padrão | Descrição |
|---|---|---|---|
| `ipsec_mode` | `string` | `"ikev2"` (padrão em `ipsec-natt*` ou quando `a_spi == ""`) ou `"static"` *(apenas em `esp4`/`esp6`; se `"static"` for declarado em `ipsec-natt*`, força `"ikev2"` com log)* | Negociação dinâmica IKEv2 vs SAs XFRM estáticas no kernel. |
| `ipsec_cipher` | `string` | `"aes-256-gcm"` (padrão), `"aes-128-gcm"`, `"chacha20-poly1305"`, `"aes-256-cbc-sha256"` | Suíte criptográfica ESP (determina também o `overhead`). |
| `xfrm_if_id` | `number` | `1` a `4294967295`; padrão: `tunnel_id` *(se `> 0`, senão `0`)* | Identificador `if_id` da interface virtual `type xfrm` no Linux. |
| `psk` | `string` | String UTF-8 sem controles (`1` a `255` bytes) ou `""` | Segredo pré-compartilhado para autenticação IKEv2 (`ipsec_mode == "ikev2"`). |
| `a_spi` / `b_spi` | `string` | Hexadecimal `^0x[0-9a-f]{1,8}$` (`!= 0x0`) ou `""` | SPI da SA unidirecional `A→B` (`a_spi`) e `B→A` (`b_spi`) no modo `"static"`. |
| `a_ipsec_key` / `b_ipsec_key` | `string` | Hexadecimal `^0x[0-9a-f]+$` de comprimento exato por cifra ou `""` | Material de chave da SA `A→B` e `B→A` no modo `"static"`: `aes-256-gcm` = `72` hex (32B key + 4B salt); `aes-128-gcm` = `40` hex (16B key + 4B salt); `chacha20-poly1305` = `72` hex (32B key + 4B salt); `aes-256-cbc-sha256` = `128` hex (primeiros 64 hex = 32B AES-256 enc, últimos 64 hex = 32B HMAC-SHA256 auth). |

#### Categoria M — OpenVPN (`openvpn-udp4`, `openvpn-udp6`, `openvpn-tcp4`, `openvpn-tcp6`)
| Chave `.ini` / `params` | Tipo | Valores / Padrão | Descrição |
|---|---|---|---|
| `ovpn_cipher` | `string` | `"AES-256-GCM"` (padrão), `"AES-128-GCM"`, `"CHACHA20-POLY1305"` | Cifra AEAD do canal de dados (`--data-ciphers`, compatível com DCO). |
| `ovpn_role` | `string` | `"auto"` (padrão), `"a-server"`, `"b-server"` | Define quem assume `tls-server` (e `listen` no TCP) e quem assume `tls-client`. Em `"auto"`, resolve-se para `"a-server"` quando A aceita entrada e B é `outbound` ou quando ambos são `"both"`; resolve-se para `"b-server"` quando A é `outbound` e B aceita entrada. |
| `ca_cert` | `string` | Base64 padrão em linha única do certificado PEM da CA ou `""` | Autoridade certificadora do túnel TLS (dispensável se usar *peer-fingerprint*). |
| `a_cert` / `b_cert` | `string` | Base64 padrão em linha única do certificado PEM da ponta A / B ou `""` | Certificado TLS de cada ponta. |
| `a_privkey` / `b_privkey` | `string` | Base64 padrão em linha única da chave privada PEM da ponta A / B ou `""` | Chave privada TLS de cada ponta. |
| `tls_crypt_key` | `string` | Base64 padrão em linha única da chave `--tls-crypt` ou `""` | Chave estática de ofuscação e autenticação do canal de controle TLS. |

#### Categoria N — MACsec IEEE 802.1AE (`macsec`)
| Chave `.ini` / `params` | Tipo | Valores / Padrão | Descrição |
|---|---|---|---|
| `macsec_mode` | `string` | `"static"` (padrão, kernel puro `ip macsec`) ou `"mka"` (`wpa_supplicant` 802.1X) | Modo de gerência de chaves SAK. |
| `macsec_cipher` | `string` | `"gcm-aes-128"` (padrão), `"gcm-aes-256"`, `"gcm-aes-xpn-128"`, `"gcm-aes-xpn-256"` | Suíte criptográfica IEEE 802.1AE. |
| `macsec_port` | `number` | `1` a `65535`; padrão `1` | Porta SCI na formação do Secure Channel Identifier. |
| `send_sci` | `boolean` | `true` (padrão) | Inclui SCI de 8 bytes no SecTAG (`32` bytes de overhead quando `true`, `24` quando `false`). |
| `a_mac` / `b_mac` | `string` | Endereço MAC canônico minúsculo `^([0-9a-f]{2}:){5}[0-9a-f]{2}$` ou `""` | MAC da interface física `a_interface` / `b_interface` (obrigatório em `"static"`). |
| `a_sak` / `b_sak` | `string` | Hexadecimal minúsculo de `32` chars (128 bits) ou `64` chars (256 bits) ou `""` | Chave SAK de transmissão de A (`a_sak`) e de B (`b_sak`) no modo `"static"`. |
| `macsec_ckn` | `string` | Hexadecimal par de `2` a `64` chars minúsculos ou `""` | Connectivity Association Key Name no modo `"mka"`. |
| `macsec_cak` | `string` | Hexadecimal minúsculo de `32` ou `64` chars ou `""` | Connectivity Association Key compartilhada no modo `"mka"`. |

---

## 7. Regras de carregamento e ordem determinística de resolução

Assim como em `./specs/vlinks.md`, o carregador **DEVE** ser tolerante a falhas
por propriedade: **nenhum erro de sintaxe em linha, variável desconhecida ou
valor inválido descarta um arquivo cujo `<name>.ini` obedeça às regras de nome
da seção 3.3 ou 3.4**. Toda ocorrência inválida **DEVE** ser registrada no log
informando arquivo, variável e motivo, aplicando-se o padrão correspondente.

A resolução de cada arquivo válido **DEVE** ocorrer exatamente nesta ordem:

1. **Identidade estrutural a partir do nome do arquivo:**
   - Extrai `name`, `prefix`, `kind` (`"p2p"` ou `"mcast"`) e `type` (seção 4.1).
   - Se `kind == "p2p"`, extrai `a_srvid`, `a_slot`, `b_srvid` e `b_slot`
     (rejeitando o arquivo inteiro caso `a_srvid >= b_srvid`).
   - Se `kind == "mcast"`, extrai `vni` (`1`–`16777215`).
2. **`uuid`:** valida como UUIDv7; se omitido ou inválido, gera novo UUIDv7
   nível 3 em minúsculas, notifica no log e tenta persistir no `.ini` (`0600`).
3. **Família externa (`family`) e tipos dos `vlinks` (`a_vlink_type`, `b_vlink_type`):**
   - Para `macsec`, determina `family` (`6` se `a_vlink_type == "lan6"` ou se
     `a_local` bruto for CIDR IPv6 válido, senão `4`); nos demais tipos,
     `family` é fixada pelo `type` (seção 4.1).
   - Em `"p2p"`, valida `a_vlink_type` e `b_vlink_type` contra `family` (padrão
     `"lanF"` em `direct*`/`macsec`, ou `"wanF"` nos demais). Em `"mcast"`,
     define `""`.
4. **Metadados independentes e `tunnel_id`:**
   - Valida `status`, `description` e `df`.
   - Valida `tunnel_id`: forçado a `0` em `direct*` e `"mcast"`; nos demais,
     inteiro `[0, 16127]` (padrão `0`).
5. **Parâmetros específicos do protocolo (`params`):**
   - Resolve todos os campos da categoria de `type` (seção 6.5), utilizando
     `tunnel_id` e `family` onde aplicável para valores padrão (`gre_key`,
     `vni`, `eoip_id`, `xfrm_if_id`, `a_l2tp_*`).
   - Determina `layer` (`"native"`, `"l2"` ou `"l3"`) e `encrypted` (`true` ou
     `false`).
6. **Ancoragem das pontas (`a_*` e `b_*` em `"p2p"`):**
   - Valida `crid`, `vlink`, `vlink_uuid`, `trusted`, `group`, `interface`,
     `mtu`, `bw_up`, `bw_down`.
   - Resolve `direction` (impondo `"outbound"` em `nat4`/`nat6`), `local`,
     `gateway`, `bind`, `endpoint` (impondo `""` em `nat4`/`nat6`) e `port`
     (aplicando padrões por `type` da seção 6.3 item 13).
   - Resolve `trusted_path` e `network` (seção 6.2).
   - Se `kind == "p2p"` e `ovpn_role == "auto"` em `openvpn-*`, resolve
     `ovpn_role` efetivo (`"a-server"` ou `"b-server"`) a partir de
     `a_direction` e `b_direction`.
7. **Endereçamento interno (`a_ipv4`, `b_ipv4`, `a_ipv6`, `b_ipv6`, `a_llv6`, `b_llv6`) e flags de roteamento (`ospfv2`, `ospfv3`, `bgp`):**
   - Aplica restrições de capacidade interna do protocolo, herança de `local`
     em `direct4`/`direct6`, ou fórmula determinística de `tunnel_id` com
     suporte a override manual CIDR conforme seção 6.4;
   - Resolve `ospfv2` (padrão `true`), `ospfv3` (padrão `true`) e `bgp` (padrão
     `false`), impondo `false` quando `kind == "mcast"` ou quando a respectiva
     família IP interna estiver ausente (seção 6.2).
8. **`path_mtu`, `overhead`, `mtu`, `ttl` e `keepalive`:**
   - Calcula `path_mtu` e `overhead` exato a partir de `type` e `params`
     resolvidos (seção 4.2);
   - Determina `mtu_min` (`1280` se houver IPv6 interno, `direct6` ou `"mcast"`,
     senão `576`) e resolve `mtu`;
   - Resolve `ttl` e `keepalive` (impondo `15` em `nat4`/`nat6` quando `0` ou
     omitido).

---

## 8. Estrutura JSON resultante

A coleção carregada de `/etc/railapp/tunnels/` **DEVE** ser representada por um
**objeto JSON** indexado por `name`, onde cada valor possui todas as **65
propriedades de raiz**:

```json
{
  "<name>": {
    "name": "<string>",
    "uuid": "<string:uuidv7>",
    "status": "on",
    "kind": "p2p",
    "prefix": "wge",
    "type": "wireguard4",
    "family": 4,
    "layer": "l3",
    "encrypted": true,
    "trusted_path": false,
    "network": "internet",
    "description": "",
    "tunnel_id": 1,
    "path_mtu": 1500,
    "overhead": 60,
    "mtu": 1440,
    "ttl": 0,
    "df": "unset",
    "keepalive": 15,
    "ospfv2": true,
    "ospfv3": true,
    "bgp": false,
    "a_srvid": "001",
    "a_slot": "a",
    "a_crid": "",
    "a_vlink": "",
    "a_vlink_uuid": "",
    "a_vlink_type": "wan4",
    "a_direction": "both",
    "a_trusted": false,
    "a_group": "default",
    "a_interface": "",
    "a_mtu": 1500,
    "a_bw_up": 0,
    "a_bw_down": 0,
    "a_local": "",
    "a_gateway": "",
    "a_bind": "",
    "a_endpoint": "",
    "a_port": 0,
    "a_ipv4": "169.254.0.5/30",
    "a_ipv6": "fd00:169:254::1:1/126",
    "a_llv6": "fe80::169:254:1:1/64",
    "b_srvid": "002",
    "b_slot": "a",
    "b_crid": "",
    "b_vlink": "",
    "b_vlink_uuid": "",
    "b_vlink_type": "wan4",
    "b_direction": "both",
    "b_trusted": false,
    "b_group": "default",
    "b_interface": "",
    "b_mtu": 1500,
    "b_bw_up": 0,
    "b_bw_down": 0,
    "b_local": "",
    "b_gateway": "",
    "b_bind": "",
    "b_endpoint": "",
    "b_port": 0,
    "b_ipv4": "169.254.0.6/30",
    "b_ipv6": "fd00:169:254::1:2/126",
    "b_llv6": "fe80::169:254:1:2/64",
    "params": {}
  }
}
```

---

## 9. Elegibilidade operacional, compatibilidade com `vlinks`, NAT, `trusted` e `group`

Como arquivos incompletos ou administrativamente desativados permanecem visíveis
no inventário JSON, subsistemas provisionadores **DEVEM** aplicar os critérios
objetivos abaixo antes de instanciar um túnel no sistema operacional.

### 9.1 Identificação do papel local do servidor

Dado o `meu_srvid` do servidor local (`./specs/servers.md`):

- Em um túnel `"p2p"`:
  - se `meu_srvid == a_srvid`: o servidor local é a **Ponta A** (`local = a_*`,
    `remote = b_*`);
  - se `meu_srvid == b_srvid`: o servidor local é a **Ponta B** (`local = b_*`,
    `remote = a_*`);
  - caso contrário: o túnel **não pertence** a este servidor e **NÃO DEVE** ser
    provisionado localmente.
- Em um túnel `"mcast"`:
  - o servidor local participa se, e somente se, `params.members` contiver pelo
    menos um token cujo prefixo de 3 dígitos seja igual a `meu_srvid` (por
    exemplo, `"001a"`), identificando o `vlink` local pelo respectivo `slot`
    (`"a"`).

### 9.2 Elegibilidade operacional individual do túnel

Um túnel `"p2p"` é **operacionalmente apto** quando satisfaz simultaneamente:

1. `status == "on"` e `uuid != ""`;
2. `mtu >= 1280` se transportar IPv6 interno (ou `type == "direct6"`), ou
   `mtu >= 576` se transportar apenas IPv4 interno, e `mtu <= path_mtu - overhead`;
3. Ambas as pontas possuem ancoragem completa: `a_local != ""`, `a_bind != ""`,
   `b_local != ""` e `b_bind != ""`;
4. **Direção e alcançabilidade compatíveis:**
   - Para protocolos **stateless ou sem roaming** (`direct*`, `ipip4`, `ip6tnl`,
     `sit4`, `gre*`, `gretap*`, `erspan*`, `eoip*`, `vxlan4/6`, `geneve4/6`,
     `fou*`, `gue*`, `bareudp*`, `esp*`, `macsec`): **ambas** as pontas
     **DEVEM** ter `vlink_type` diferente de `nat4`/`nat6`, `direction == "both"`,
     `a_endpoint != ""` e `b_endpoint != ""`;
   - Para protocolos **com sessão ou roaming sobre NAT** (`wireguard*`,
     `openvpn-*`, `ipsec-natt*`, `l2tp*`): existe pelo menos um sentido viável
     em que o iniciador tem `direction` em `{"both", "outbound"}` e o receptor
     tem `direction` em `{"both", "inbound"}` com `endpoint != ""` e `port >= 1`;
   - Se qualquer ponta for `nat4` ou `nat6`, `keepalive >= 1`;
5. **Regras de topologia por `type`:**
   - `direct4` exige `a_vlink_type == "lan4"`, `b_vlink_type == "lan4"`,
     `a_interface != ""` e `b_interface != ""`;
   - `direct6` exige `a_vlink_type == "lan6"`, `b_vlink_type == "lan6"`,
     `a_interface != ""` e `b_interface != ""`;
   - `macsec` exige `a_vlink_type == b_vlink_type` em `{"lan4", "lan6"}`,
     `a_gateway == ""` e `b_gateway == ""` (enlace Ethernet L2 direto sem salto
     roteado), `a_interface != ""` e `b_interface != ""`;
6. **Endereçamento interno presente:** possui pelo menos `a_ipv4 != "" && b_ipv4 != ""`
   (na mesma sub-rede em `direct4` sem gateway, ou CIDRs válidos nas pontas) **ou**
   `a_ipv6 != "" && b_ipv6 != ""` **ou** `a_llv6 != "" && b_llv6 != ""`;
7. **Parâmetros obrigatórios do protocolo completos em `params`:**
   - `vxlan4/6`, `geneve4/6`: `vni >= 1`, `a_port >= 1`, `b_port >= 1`;
   - `bareudp4/6`: `a_port >= 1`, `b_port >= 1`;
   - `fou*`, `gue*`: `a_port >= 1`, `b_port >= 1` (ambos os lados escutam em sua
     porta UDP);
   - `l2tp*`: `a_l2tp_tid >= 1`, `b_l2tp_tid >= 1`, `a_l2tp_sid >= 1`,
     `b_l2tp_sid >= 1`, e portas válidas conforme direção;
   - `wireguard*`: `a_privkey != ""`, `a_pubkey != ""`, `b_privkey != ""`,
     `b_pubkey != ""`, sendo `pubkey` matematicamente derivada de `privkey` em
     cada ponta e `a_pubkey != b_pubkey`;
   - `esp*` / `ipsec-natt*`: `xfrm_if_id >= 1`; se `ipsec_mode == "ikev2"`,
     `psk != ""`; se `ipsec_mode == "static"`, `a_spi != ""`, `b_spi != ""`,
     `a_ipsec_key != ""` e `b_ipsec_key != ""`;
   - `openvpn-*`: `a_cert != ""`, `a_privkey != ""`, `b_cert != ""`,
     `b_privkey != ""`;
   - `macsec`: se `macsec_mode == "static"`, `a_mac != ""`, `b_mac != ""`,
     `a_mac != b_mac`, `a_sak != ""` e `b_sak != ""`; se `macsec_mode == "mka"`,
     `macsec_ckn != ""` e `macsec_cak != ""`.

Um túnel `"mcast"` (`vxlan-mcast4` / `vxlan-mcast6`) é **operacionalmente apto**
quando:
1. `status == "on"` e `uuid != ""`;
2. `mtu >= 1280` e `mtu <= path_mtu - overhead`;
3. `params.vni >= 1`, `params.mcast_group != ""`, `params.dstport >= 1`,
   `params.bridge != ""` e `params.members` contém **pelo menos 2 servidores
   distintos**.

### 9.3 Validação cruzada contra `/etc/railapp/vlinks/` e unicidade de recursos

Ao reconciliar o túnel com o manifesto local (ou global) de `vlinks`
(`./specs/vlinks.md`):

1. **Integridade da âncora e do `slot`:** o `vlink` local referenciado por
   `vlink_uuid` (ou `vlink` caso `vlink_uuid == ""`) **DEVE** existir em
   `/etc/railapp/vlinks/`, estar operacionalmente apto (`vlinks.md` seção 8.1),
   possuir `vlink.network == tunnel.network` e ocupar exatamente a posição
   `slot` (`a`–`z`) da seção 3.2.
2. **Autorização de protocolo (`vlink.protocols`):** para todos os tipos
   encapsulados, `tunnel.type` **DEVE** pertencer ao conjunto expandido de
   `protocols` do `vlink` ancorado (`vlinks.md` seção 5.7.1). Em `"mcast"`, o
   `vlink` local **DEVE** ser `lan4`/`lan6` e permitir `vxlan-mcast4`/`6`.
3. **Conformidade com expressões de portas (`udp_*ports` / `tcp_*ports`):**
   - Na ponta que aceita conexões entrantes (`direction` em `{"both", "inbound"}`),
     sua `port` **DEVE** pertencer a `udp_dports` (para túneis UDP) ou
     `tcp_dports` (para `openvpn-tcp*`), quando a respectiva expressão no
     `vlink` não for `""`;
   - Na ponta que inicia conexões usando porta local fixa (`port > 0` em
     WireGuard, IPsec NAT-T, L2TP, OpenVPN UDP/TCP ou FOU/GUE com
     `auto_sport == false`), sua `port` **DEVE** pertencer a `udp_sports` ou
     `tcp_sports`, quando não vazia.
4. **Prevenção de colisão local de portas, chaves de multiplexação e IPs:**
   entre todos os túneis ativos no mesmo servidor:
   - Dois túneis UDP/TCP **NÃO DEVEM** escutar na mesma tupla
     `(bind, proto_l4, port)`, exceto drivers que demultiplexam nativamente a
     mesma `dstport` por VNI (`vxlan*`, `geneve*`), por EtherType (`bareudp*`)
     ou por protocolo IP interno idêntico (`fou*`/`gue*` + `gre_key` distinto);
   - Dois túneis sem chave de multiplexação sobre IP (`ipip4`, `sit4`, `ip6tnl`,
     ou `gre*`/`gretap*` com `gre_key == 0`) **NÃO DEVEM** compartilhar o mesmo
     par `(local_bind, remote_endpoint)`;
   - Dois túneis XFRM (`esp*`, `ipsec-natt*`) no mesmo servidor **NÃO DEVEM**
     reutilizar o mesmo `xfrm_if_id`;
   - Dois túneis `"p2p"` ativos **NÃO DEVEM** reutilizar o mesmo `tunnel_id`
     (`> 0`) nem sobrepor prefixos internos `ipv4`/`ipv6`.

### 9.4 Semântica de `trusted` (`trusted_path`) e `group`

1. **Confiança e criptografia (`encrypted` vs `trusted_path`):**
   - Um enlace oferece **confidencialidade/isolamento** quando
     `encrypted == true || trusted_path == true`.
   - Túneis sem criptografia sobre caminhos não confiáveis
     (`encrypted == false && trusted_path == false`, ex.: `gre4` ou `vxlan4`
     pela Internet) são aceitos quando declarados no manifesto, expondo ambos
     os booleanos `false` no JSON para auditoria e políticas de roteamento.
   - **RECOMENDA-SE** que geradores automáticos de malha selecionem apenas
     protocolos com `encrypted == true` quando `trusted_path == false`, podendo
     optar por `direct*` ou encapsulamentos leves sem criptografia quando
     `trusted_path == true`.
2. **Grupo físico de risco compartilhado (`a_group` e `b_group`):**
   - Dois túneis entre o mesmo par de servidores `(a_srvid, b_srvid)` que
     possuam o mesmo `a_group` (ex.: `eth0-v4` `nat4` e `eth0-v6` `wan6` ambos
     em `group="fibra-isp"`) ou o mesmo `b_group` compartilham o mesmo circuito
     físico subjacente: uma ruptura de fibra derruba ambos simultaneamente e o
     tráfego de ambos disputa a mesma banda física (`bw_up`/`bw_down`).
   - O cadastro simultâneo de ambos é permitido no manifesto, mas
     **RECOMENDA-SE** que planejadores automáticos evitem instanciar túneis
     duplicados disputando o mesmo par `(a_group, b_group)` — preferindo, em
     *dual-stack* assimétrico `nat4` + `wan6`, o enlace `wan6` direto (sem
     estado de CGNAT), ou, em *dual-stack* público simétrico `wan4` + `wan6`, a
     família de menor `overhead` ou menor latência medida — e que camadas de
     roteamento não somem a capacidade nominal de túneis do mesmo `group`.

---

## 10. Exemplos completos

Considere um cluster com três servidores (`001`, `002` e `003`) e quatro
arquivos em `/etc/railapp/tunnels/`:

1. `wge-001a-002a.ini` — Túnel WireGuard IPv4 atravessando CGNAT unilateral
   (`001a` é `nat4`, `002a` é `wan4`; `keepalive` resolvido automaticamente como
   `15` e `mtu` como `1440`);
2. `grx-001a-003b.ini` — Túnel GRE L3 sobre IPv6 entre o primeiro link IPv6 de
   `001` (`mtu=1500`) e o segundo link IPv6 de `003` (`slot=b`, PPPoE com
   `mtu=1492`), usando `tunnel_id=42` (`0x2a` em hex) e `gre_key=42`
   (`overhead=56`, `mtu=1436`);
3. `lan-001a-002a.ini` — Enlace direto sem encapsulamento (`direct4`) sobre
   VLAN dedicada confiável (`trusted=on`, Jumbo Frames `mtu=9000`);
4. `vxm-100123.ini` — Switch virtual distribuído VXLAN Multicast IPv4 em bridge
   L2 (`br-100123`) unindo `001a`, `002a` e `003a` na mesma VLAN local.

### 10.1 Conteúdo dos arquivos `.ini`

`/etc/railapp/tunnels/wge-001a-002a.ini`:
```ini
uuid=019e9b40-1000-7a11-8b22-001122334455
tunnel_id=1
description=WireGuard CGNAT 001a para matriz 002a
a_crid=60c0ffeec0ffeec0ffeec0ffeec0ffee
a_vlink=eth0-v4
a_vlink_uuid=019e9af0-1000-7000-8000-000000000001
a_vlink_type=nat4
a_group=fibra-isp
a_interface=eth0
a_bw_up=250
a_bw_down=500
a_local=192.168.15.10/24
a_gateway=192.168.15.1
b_crid=a0c0ffeec0ffeec0ffeec0ffeec0ffee
b_vlink=ens192-v4
b_vlink_uuid=019e9ace-a992-79d2-9460-e33944a68428
b_vlink_type=wan4
b_group=isp-principal
b_interface=ens192
b_bw_up=1000
b_bw_down=1000
b_local=198.18.7.2/30
b_gateway=198.18.7.1
b_port=51820
a_privkey=WBe3lwkChz2kWhIYl2/7TDCvH081vq5UHbzXlcJ29VA=
a_pubkey=J1eQKNoXOGH8dKNmDpqbo/zNXgFZcIi+k0atnz8WgRc=
b_privkey=IGoeH0b3aXRsKG6CfKNlP+w82I4mFgJ3nCyeRC1Qh20=
b_pubkey=Qo/S1nlTW8ye9Lq1IQn4mkHTYD31dTEiA2x+jzDyRgA=
psk=qxakHWyngxvIGXUe8Q+wY8BKYI8gO9dp74r6bVpPALU=
```

`/etc/railapp/tunnels/grx-001a-003b.ini`:
```ini
uuid=019e9b41-2000-7b33-9c44-5566778899aa
tunnel_id=42
description=GRE sobre IPv6 com key automatica 42
a_crid=60c0ffeec0ffeec0ffeec0ffeec0ffee
a_vlink=eth0-v6
a_vlink_uuid=019e9af0-1000-7000-8000-000000000002
a_vlink_type=wan6
a_group=fibra-isp
a_interface=eth0
a_bw_up=250
a_bw_down=500
a_local=2001:db8:cafe::10/64
a_gateway=fe80::1
b_crid=40c0ffeec0ffeec0ffeec0ffeec0ffee
b_vlink=pppoe-v6
b_vlink_uuid=019e9af5-9000-7111-8222-abcdef012345
b_vlink_type=wan6
b_group=isp-secundario
b_interface=pppoe0
b_mtu=1492
b_bw_up=300
b_bw_down=600
b_local=2001:db8:200::2/64
b_gateway=fe80::1
```

`/etc/railapp/tunnels/lan-001a-002a.ini`:
```ini
uuid=019e9b42-3000-7c55-ad66-aabbccddeeff
network=dc-sp-vlan10
description=Adjacencia direta L2/L3 no rack SP1
a_crid=60c0ffeec0ffeec0ffeec0ffeec0ffee
a_vlink=vlan10
a_vlink_uuid=019e9ad2-3300-7ee1-a222-ccddeeff0001
a_vlink_type=lan4
a_trusted=on
a_group=lan-interna
a_interface=vlan10
a_mtu=9000
a_bw_up=10000
a_bw_down=10000
a_local=10.10.0.1/24
b_crid=a0c0ffeec0ffeec0ffeec0ffeec0ffee
b_vlink=vlan10
b_vlink_uuid=019e9ad2-3300-7ee1-a222-ccddeeff0011
b_vlink_type=lan4
b_trusted=on
b_group=lan-interna
b_interface=vlan10
b_mtu=9000
b_bw_up=10000
b_bw_down=10000
b_local=10.10.0.2/24
```

`/etc/railapp/tunnels/vxm-100123.ini`:
```ini
uuid=019e9b43-4000-7d77-be88-112233445566
network=dc-sp-vlan10
description=DVS VXLAN Multicast de containers SP1
trusted_path=on
path_mtu=9000
mcast_group=239.255.1.123
dstport=4789
bridge=br-100123
members=001a,002a,003a
```

### 10.2 Objeto JSON montado pelo carregador

```json
{
  "grx-001a-003b": {
    "name": "grx-001a-003b",
    "uuid": "019e9b41-2000-7b33-9c44-5566778899aa",
    "status": "on",
    "kind": "p2p",
    "prefix": "grx",
    "type": "gre6",
    "family": 6,
    "layer": "l3",
    "encrypted": false,
    "trusted_path": false,
    "network": "internet",
    "description": "GRE sobre IPv6 com key automatica 42",
    "tunnel_id": 42,
    "path_mtu": 1492,
    "overhead": 56,
    "mtu": 1436,
    "ttl": 64,
    "df": "unset",
    "keepalive": 0,
    "ospfv2": true,
    "ospfv3": true,
    "bgp": false,
    "a_srvid": "001",
    "a_slot": "a",
    "a_crid": "60c0ffeec0ffeec0ffeec0ffeec0ffee",
    "a_vlink": "eth0-v6",
    "a_vlink_uuid": "019e9af0-1000-7000-8000-000000000002",
    "a_vlink_type": "wan6",
    "a_direction": "both",
    "a_trusted": false,
    "a_group": "fibra-isp",
    "a_interface": "eth0",
    "a_mtu": 1500,
    "a_bw_up": 250,
    "a_bw_down": 500,
    "a_local": "2001:db8:cafe::10/64",
    "a_gateway": "fe80::1",
    "a_bind": "2001:db8:cafe::10",
    "a_endpoint": "2001:db8:cafe::10",
    "a_port": 0,
    "a_ipv4": "169.254.0.169/30",
    "a_ipv6": "fd00:169:254::2a:1/126",
    "a_llv6": "fe80::169:254:2a:1/64",
    "b_srvid": "003",
    "b_slot": "b",
    "b_crid": "40c0ffeec0ffeec0ffeec0ffeec0ffee",
    "b_vlink": "pppoe-v6",
    "b_vlink_uuid": "019e9af5-9000-7111-8222-abcdef012345",
    "b_vlink_type": "wan6",
    "b_direction": "both",
    "b_trusted": false,
    "b_group": "isp-secundario",
    "b_interface": "pppoe0",
    "b_mtu": 1492,
    "b_bw_up": 300,
    "b_bw_down": 600,
    "b_local": "2001:db8:200::2/64",
    "b_gateway": "fe80::1",
    "b_bind": "2001:db8:200::2",
    "b_endpoint": "2001:db8:200::2",
    "b_port": 0,
    "b_ipv4": "169.254.0.170/30",
    "b_ipv6": "fd00:169:254::2a:2/126",
    "b_llv6": "fe80::169:254:2a:2/64",
    "params": {
      "gre_key": 42,
      "gre_csum": false,
      "gre_seq": false,
      "encaplimit": 4
    }
  },
  "lan-001a-002a": {
    "name": "lan-001a-002a",
    "uuid": "019e9b42-3000-7c55-ad66-aabbccddeeff",
    "status": "on",
    "kind": "p2p",
    "prefix": "lan",
    "type": "direct4",
    "family": 4,
    "layer": "native",
    "encrypted": false,
    "trusted_path": true,
    "network": "dc-sp-vlan10",
    "description": "Adjacencia direta L2/L3 no rack SP1",
    "tunnel_id": 0,
    "path_mtu": 9000,
    "overhead": 0,
    "mtu": 9000,
    "ttl": 0,
    "df": "unset",
    "keepalive": 0,
    "ospfv2": true,
    "ospfv3": false,
    "bgp": false,
    "a_srvid": "001",
    "a_slot": "a",
    "a_crid": "60c0ffeec0ffeec0ffeec0ffeec0ffee",
    "a_vlink": "vlan10",
    "a_vlink_uuid": "019e9ad2-3300-7ee1-a222-ccddeeff0001",
    "a_vlink_type": "lan4",
    "a_direction": "both",
    "a_trusted": true,
    "a_group": "lan-interna",
    "a_interface": "vlan10",
    "a_mtu": 9000,
    "a_bw_up": 10000,
    "a_bw_down": 10000,
    "a_local": "10.10.0.1/24",
    "a_gateway": "",
    "a_bind": "10.10.0.1",
    "a_endpoint": "10.10.0.1",
    "a_port": 0,
    "a_ipv4": "10.10.0.1/24",
    "a_ipv6": "",
    "a_llv6": "",
    "b_srvid": "002",
    "b_slot": "a",
    "b_crid": "a0c0ffeec0ffeec0ffeec0ffeec0ffee",
    "b_vlink": "vlan10",
    "b_vlink_uuid": "019e9ad2-3300-7ee1-a222-ccddeeff0011",
    "b_vlink_type": "lan4",
    "b_direction": "both",
    "b_trusted": true,
    "b_group": "lan-interna",
    "b_interface": "vlan10",
    "b_mtu": 9000,
    "b_bw_up": 10000,
    "b_bw_down": 10000,
    "b_local": "10.10.0.2/24",
    "b_gateway": "",
    "b_bind": "10.10.0.2",
    "b_endpoint": "10.10.0.2",
    "b_port": 0,
    "b_ipv4": "10.10.0.2/24",
    "b_ipv6": "",
    "b_llv6": "",
    "params": {}
  },
  "vxm-100123": {
    "name": "vxm-100123",
    "uuid": "019e9b43-4000-7d77-be88-112233445566",
    "status": "on",
    "kind": "mcast",
    "prefix": "vxm",
    "type": "vxlan-mcast4",
    "family": 4,
    "layer": "l2",
    "encrypted": false,
    "trusted_path": true,
    "network": "dc-sp-vlan10",
    "description": "DVS VXLAN Multicast de containers SP1",
    "tunnel_id": 0,
    "path_mtu": 9000,
    "overhead": 50,
    "mtu": 8950,
    "ttl": 64,
    "df": "unset",
    "keepalive": 0,
    "ospfv2": false,
    "ospfv3": false,
    "bgp": false,
    "a_srvid": "",
    "a_slot": "",
    "a_crid": "",
    "a_vlink": "",
    "a_vlink_uuid": "",
    "a_vlink_type": "",
    "a_direction": "",
    "a_trusted": false,
    "a_group": "",
    "a_interface": "",
    "a_mtu": 0,
    "a_bw_up": 0,
    "a_bw_down": 0,
    "a_local": "",
    "a_gateway": "",
    "a_bind": "",
    "a_endpoint": "",
    "a_port": 0,
    "a_ipv4": "",
    "a_ipv6": "",
    "a_llv6": "",
    "b_srvid": "",
    "b_slot": "",
    "b_crid": "",
    "b_vlink": "",
    "b_vlink_uuid": "",
    "b_vlink_type": "",
    "b_direction": "",
    "b_trusted": false,
    "b_group": "",
    "b_interface": "",
    "b_mtu": 0,
    "b_bw_up": 0,
    "b_bw_down": 0,
    "b_local": "",
    "b_gateway": "",
    "b_bind": "",
    "b_endpoint": "",
    "b_port": 0,
    "b_ipv4": "",
    "b_ipv6": "",
    "b_llv6": "",
    "params": {
      "vni": 100123,
      "mcast_group": "239.255.1.123",
      "dstport": 4789,
      "bridge": "br-100123",
      "learning": true,
      "udp_csum": false,
      "members": "001a,002a,003a"
    }
  },
  "wge-001a-002a": {
    "name": "wge-001a-002a",
    "uuid": "019e9b40-1000-7a11-8b22-001122334455",
    "status": "on",
    "kind": "p2p",
    "prefix": "wge",
    "type": "wireguard4",
    "family": 4,
    "layer": "l3",
    "encrypted": true,
    "trusted_path": false,
    "network": "internet",
    "description": "WireGuard CGNAT 001a para matriz 002a",
    "tunnel_id": 1,
    "path_mtu": 1500,
    "overhead": 60,
    "mtu": 1440,
    "ttl": 0,
    "df": "unset",
    "keepalive": 15,
    "ospfv2": true,
    "ospfv3": true,
    "bgp": false,
    "a_srvid": "001",
    "a_slot": "a",
    "a_crid": "60c0ffeec0ffeec0ffeec0ffeec0ffee",
    "a_vlink": "eth0-v4",
    "a_vlink_uuid": "019e9af0-1000-7000-8000-000000000001",
    "a_vlink_type": "nat4",
    "a_direction": "outbound",
    "a_trusted": false,
    "a_group": "fibra-isp",
    "a_interface": "eth0",
    "a_mtu": 1500,
    "a_bw_up": 250,
    "a_bw_down": 500,
    "a_local": "192.168.15.10/24",
    "a_gateway": "192.168.15.1",
    "a_bind": "192.168.15.10",
    "a_endpoint": "",
    "a_port": 0,
    "a_ipv4": "169.254.0.5/30",
    "a_ipv6": "fd00:169:254::1:1/126",
    "a_llv6": "fe80::169:254:1:1/64",
    "b_srvid": "002",
    "b_slot": "a",
    "b_crid": "a0c0ffeec0ffeec0ffeec0ffeec0ffee",
    "b_vlink": "ens192-v4",
    "b_vlink_uuid": "019e9ace-a992-79d2-9460-e33944a68428",
    "b_vlink_type": "wan4",
    "b_direction": "both",
    "b_trusted": false,
    "b_group": "isp-principal",
    "b_interface": "ens192",
    "b_mtu": 1500,
    "b_bw_up": 1000,
    "b_bw_down": 1000,
    "b_local": "198.18.7.2/30",
    "b_gateway": "198.18.7.1",
    "b_bind": "198.18.7.2",
    "b_endpoint": "198.18.7.2",
    "b_port": 51820,
    "b_ipv4": "169.254.0.6/30",
    "b_ipv6": "fd00:169:254::1:2/126",
    "b_llv6": "fe80::169:254:1:2/64",
    "params": {
      "a_privkey": "WBe3lwkChz2kWhIYl2/7TDCvH081vq5UHbzXlcJ29VA=",
      "a_pubkey": "J1eQKNoXOGH8dKNmDpqbo/zNXgFZcIi+k0atnz8WgRc=",
      "b_privkey": "IGoeH0b3aXRsKG6CfKNlP+w82I4mFgJ3nCyeRC1Qh20=",
      "b_pubkey": "Qo/S1nlTW8ye9Lq1IQn4mkHTYD31dTEiA2x+jzDyRgA=",
      "psk": "qxakHWyngxvIGXUe8Q+wY8BKYI8gO9dp74r6bVpPALU="
    }
  }
}
```
