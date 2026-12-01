# ospf — Roteamento dinâmico OSPFv2/OSPFv3 por latência unidirecional e política anti-loop

> Especificação normativa do cálculo de custo OSPF baseado em latência, do protocolo de sondagem *ping-pong* 3-way unidirecional, da filtragem estatística e histerese, da configuração OSPFv2/OSPFv3 + BFD sobre FRRouting (`frr`), da política estrita de rotas permitidas e do bloqueio anti-recursão de sub-redes de *underlay*.
> Versão do documento: **0.3** · Data: 2026-12-01
>
> Este documento integra-se sobre `./specs/go-standard.md`, `./specs/servers.md`, `./specs/vlinks.md`, `./specs/tunnels.md` e `./specs/kvmesh.md`. Governa o daemon `./apps/railapp-ospf/`, os subcomandos `railappctl ospf` e a geração declarativa de configuração para o FRRouting (`zebra`, `ospfd`, `ospf6d` e `bfdd`).

As palavras **DEVE**, **NÃO DEVE**, **PODE** e **RECOMENDA-SE** têm o sentido
normativo usual: DEVE é obrigatório, PODE é opcional, RECOMENDA-SE é o
caminho preferido salvo motivo contrário.

---

## 1. Objetivo

A especificação de `ospf` define como os servidores Linux da malha RailApp
trocam rotas dinamicamente em IPv4 (**OSPFv2**, RFC 2328) e IPv6 (**OSPFv3**,
RFC 5340) sobre os túneis e enlaces provisionados em `./specs/tunnels.md`,
selecionando caminhos ótimos pela **menor latência unidirecional real** em cada
sentido de tráfego:

1. **Custo contínuo por fórmula de latência:** o custo de saída de cada
   interface OSPF é calculado por fórmula inteira determinística na escala de
   **`256` pontos por milissegundo** (`0,256 ponto/µs`), cobrindo desde enlaces
   locais sub-milissegundo (`1` a `255` pontos) até enlaces intercontinentais de
   `~256 ms` (`65534` pontos), reservando `65535` exclusivamente para o estado
   *Max-Metric* (RFC 6987).
2. **Medição unidirecional (*ping-pong* 3-way):** um protocolo leve sobre UDP
   restrito ao interior de cada túnel separa o tempo de envio (`TX`) do tempo de
   resposta (`RX`) usando 4 carimbos de tempo com guarda de sanidade de relógio
   NTP (`adjtimex`), aplicando em cada ponta o custo exato do seu próprio
   sentido de transmissão.
3. **Estabilidade operacional:** coletas a cada **`15s`** em micro-rajadas,
   avaliação pela **média das menores latências** em janela deslizante e banda
   morta de **histerese** evitam oscilações espúrias e tempestades de LSAs,
   enquanto o **BFD** provê convergência sub-segundo em quedas reais de túnel.
4. **Isolamento estrito de rotas e prevenção de *loop* de túnel:** o OSPF
   anuncia **exclusivamente** as rotas naturais das interfaces OSPF ativas, as
   loopbacks determinísticas (`lo4/32` e `lo6/128`) e as redes privadas IPv4
   conectadas em **`10.128.0.0/9`**. Uma política explícita de dupla barreira
   (na exportação OSPF e na instalação na FIB do kernel via Zebra) **proíbe
   terminantemente** o compartilhamento ou aprendizado de qualquer endereço ou
   sub-rede presente nas configurações de links (`server.address`, `vlink.local`,
   `vlink.bind`, `vlink.endpoint`, `vlink.gateway`), impedindo que um servidor
   tente alcançar o IP externo de sustentação de um túnel por dentro do próprio
   túnel.
5. **Desacoplamento do `kvsync`:** medições de latência e custos dinâmicos são
   estados efêmeros locais de plano de controle e **NÃO DEVEM** ser gravados no
   banco distribuído `kvsync` (`./specs/kvsync.md`), preservando o log imutável
   apenas para dados cadastrais e declarativos.

### 1.1 Fora do escopo

Este padrão **não** descreve e **não** define:

- **Protocolo BGP (`server.asn > 0` e `tunnel.bgp == true`) e Babel:** embora
  `./specs/tunnels.md` preveja o booleano `bgp` por túnel e `./specs/servers.md`
  defina `asn`, a operação de sessões iBGP/eBGP pertence a especificação futura.
- **Criação de interfaces de túnel ou loopbacks no kernel:** responsabilidade
  exclusiva do `railapp-netd` (`./specs/kvmesh.md` seção 6).
- **Compartilhamento de outras faixas RFC 1918 (`10.0.0.0/9`, `172.16.0.0/12`,
  `192.168.0.0/16`), CGNAT (`100.64.0.0/10`), rotas *default* ou prefixos IPv6
  de *workloads*:** permanecem bloqueados nesta versão e serão tratados em
  evolução futura.
- **Topologias OSPF multi-área (ABR / NSSA / Stub Areas):** todos os nós operam
  na área única `0.0.0.0` para preservar visibilidade integral da métrica de
  latência ponta a ponta.

---

## 2. Conceitos

| Termo | Definição |
|---|---|
| **Motor de roteamento (`frr`)** | Suíte FRRouting instalada no sistema operacional Linux, utilizando os daemons `zebra` (RIB/FIB), `ospfd` (OSPFv2), `ospf6d` (OSPFv3) e `bfdd` (BFD). |
| **Controlador local (`railapp-ospf`)** | Daemon Go supervisionado por `systemd` que executa as sondas de latência nos túneis, reconcilia a política OSPF/Zebra/BFD e atualiza custos dinâmicos. |
| **`router-id`** | Identificador OSPF de 32 bits em notação IPv4 pontuada, obrigatoriamente igual a `server.lo4` (`169.254.252.X`, `./specs/servers.md`). |
| **Custo de saída (`tx_cost`)** | Inteiro de 16 bits sem sinal (`1` a `65535`) aplicado na interface local OSPF que governa o custo de enviar pacotes **deste** servidor para o vizinho através daquele túnel. |
| **Custo *Max-Metric* (`65535`)** | Teto máximo de custo OSPF (RFC 6987) reservado exclusivamente para túneis ainda sem medição (*cold-start*), com perda total de sondas ou em drenagem de manutenção. |
| **Sonda 3-way (`PING`/`PONG`/`ACK`)** | Troca de 3 datagramas UDP pelo interior do túnel que coleta 4 carimbos de tempo (`T1`, `T2`, `T3`, `T4`) e entrega o resultado simultaneamente às duas pontas. |
| **`RTT_mono`** | Tempo de ida e volta líquido medido por relógio monotônico local descontado o tempo interno de processamento do par remoto, imune a ajustes de NTP. |
| **Rotas naturais OSPF** | Sub-redes diretamente atribuídas às interfaces onde o protocolo OSPF está ativo (ex.: `/30` em `169.254.0.0/16` e `/126` em `fd00:169:254::/64`). |
| ***Underlay Blocklist*** | Conjunto proibido formado por todas as sub-redes e IPs de sustentação externa dos links e servidores (`address`, `local`, `bind`, `endpoint`, `gateway`), bloqueado na exportação e na FIB. |

---

## 3. Cálculo determinístico do custo OSPF

### 3.1 Fórmula matemática contínua

O custo OSPF **NÃO DEVE** utilizar tabelas estáticas de faixas ou degraus
discretos. Todo custo operacional de um enlace medido **DEVE** ser derivado
diretamente da latência efetiva de envio em **microssegundos inteiros**
($L_{\mu s} \ge 0$), onde **$1\text{ ms}$ ($1000\,\mu\text{s}$) equivale a
`256` pontos de custo**:

$$\text{cost}_{\text{raw}}(L_{\mu s}) = \left\lfloor \frac{L_{\mu s} \times 256}{1000} \right\rfloor$$

$$\text{cost}(L_{\mu s}) = \min\!\Big(65534,\; \max\!\big(1,\; \text{cost}_{\text{raw}}(L_{\mu s})\big)\Big)$$

Regras obrigatórias de cálculo:

1. **Aritmética inteira exata:** a implementação em Go **DEVE** calcular a
   divisão inteira `(latUs * 256) / 1000` em inteiros de 64 bits (`int64` /
   `uint64`), evitando ponto flutuante IEEE 754 para garantir determinismo bit a
   bit em qualquer arquitetura de CPU.
2. **Piso mínimo (`1`):** como o protocolo OSPF (RFC 2328) não admite custo `0`
   em interfaces de trânsito, qualquer latência entre `0 µs` e `7 µs`
   (`cost_raw <= 1`) produz custo **`1`**.
3. **Teto operacional medido (`65534`):** qualquer latência medida igual ou
   superior a `255.993 µs` (`~255,99 ms`, onde $\lfloor 255993 \times 256 / 1000 \rfloor = 65534$)
   é limitada a **`65534`**, preservando `65535` para sinalização de último
   recurso (seção 3.2).
4. **Aplicação dual-stack uniforme:** quando um túnel opera simultaneamente com
   `ospfv2 == true` e `ospfv3 == true`, o mesmo valor inteiro `cost` calculado
   para aquela interface **DEVE** ser aplicado tanto em `ip ospf cost` quanto em
   `ipv6 ospf6 cost`.

Correspondência ilustrativa gerada pela fórmula:

| Latência de envio ($L_{\mu s}$) | Cálculo $\lfloor L_{\mu s} \times 256 / 1000 \rfloor$ | Custo OSPF resultante |
|---|---|---|
| `0 µs` – `7 µs` | `0` – `1` | **`1`** *(piso mínimo)* |
| `50 µs` (`0,05 ms`) | `12` | **`12`** |
| `100 µs` (`0,10 ms`) | `25` | **`25`** |
| `150 µs` (`0,15 ms`) | `38` | **`38`** |
| `250 µs` (`0,25 ms`) | `64` | **`64`** |
| `300 µs` (`0,30 ms`) | `76` | **`76`** |
| `500 µs` (`0,50 ms`) | `128` | **`128`** |
| `750 µs` (`0,75 ms`) | `192` | **`192`** |
| `950 µs` (`0,95 ms`) | `243` | **`243`** |
| `1.000 µs` (`1 ms`) | `256` | **`256`** |
| `10.000 µs` (`10 ms`) | `2560` | **`2560`** |
| `50.000 µs` (`50 ms`) | `12800` | **`12800`** |
| `100.000 µs` (`100 ms`) | `25600` | **`25600`** |
| `250.000 µs` (`250 ms`) | `64000` | **`64000`** |
| `255.000 µs` (`255 ms`) | `65280` | **`65280`** |
| `>= 255.993 µs` (`~256 ms+`) | `>= 65534` | **`65534`** *(teto medido)* |
| *Sem medição / falha / drenagem* | *(estado especial)* | **`65535`** *(Max-Metric)* |

### 3.2 Reserva semântica do custo `65535` (*Max-Metric*)

O custo **`65535`** (RFC 6987) significa que o enlace só deve transportar
tráfego caso **nenhum outro caminho alternativo** exista na topologia OSPF. Ele
**DEVE** ser aplicado exclusivamente nas três situações abaixo:

1. **Inicialização sem amostras (*cold-start*):** toda interface OSPF nasce na
   configuração inicial do FRR com custo **`65535`**. Isso impede que um túnel
   recém-criado de alta latência (ex.: `180 ms`) sequestre tráfego de um enlace
   ótimo (`2 ms`) durante os primeiros segundos antes da primeira medição.
2. **Perda total consecutiva de sondas:** se todas as tentativas de sondagem de
   **`2` ciclos consecutivos** (`30s`) falharem sem resposta válida (mesmo que o
   Hello OSPF ocasionalmente passe), o custo da interface é elevado
   imediatamente para **`65535`** e a janela histórica de amostras daquele túnel
   é esvaziada.
3. **Modo de sobrecarga / manutenção (*overload*):** quando `overload=on`
   estiver configurado em `/etc/railapp/ospf.ini` ou durante o desligamento
   gracioso (`SIGTERM`) do serviço.

---

## 4. Medição unidirecional de latência (*Ping-Pong* 3-Way)

### 4.1 Motivação e limitação do `ping` convencional

Utilitários ICMP Echo (`ping`) medem apenas o tempo de ida e volta somado
($\text{RTT} = d_{A\to B} + d_{B\to A}$). Na Internet e em links corporativos
assimétricos:

- O roteamento BGP externo de ida pode percorrer operadoras/IXPs diretos
  (`5 ms`) enquanto a volta sofre desvio inter-regional (`80 ms`);
- Enlaces com upload menor que download (`bw_up < bw_down`) ou CGNAT sofrem
  enfileiramento (*bufferbloat*) em apenas um dos sentidos;
- Como cada roteador OSPF decide independentemente por qual interface **enviar**
  um pacote, o custo configurado na Ponta A deve refletir $d_{A\to B}$ e o custo
  configurado na Ponta B deve refletir $d_{B\to A}$.

### 4.2 Transporte, isolamento por interface e endereçamento da sonda

1. **Porta e protocolo:** o daemon `railapp-ospf` utiliza datagramas **UDP** na
   porta padrão **`48101`** (configurável via `probe_port` em `/etc/railapp/ospf.ini`).
2. **Vinculação estrita à interface do túnel (`SO_BINDTODEVICE`):**
   - Cada túnel elegível possui seu próprio *socket* UDP vinculado diretamente
     à interface Linux do túnel via `setsockopt(..., SOL_SOCKET, SO_BINDTODEVICE, <iface>)`
     (onde `<iface>` é `tunnel.name` nos túneis encapsulados ou `a_interface` /
     `b_interface` em `direct4`/`direct6`).
   - Essa vinculação é **obrigatória** para garantir que os pacotes de sonda
     atravessem fisicamente aquele túnel específico mesmo quando a tabela de
     roteamento principal preferir outro túnel de menor custo entre os mesmos
     dois servidores, além de impedir recepção de pacotes vindos da WAN pública.
3. **Endereços IP de origem e destino da sonda:**
   - Se o túnel possuir endereçamento interno IPv4 (`a_ipv4 != ""` e
     `b_ipv4 != ""`): faz *bind* no IP local sem máscara de `a_ipv4`/`b_ipv4` e
     envia para o IP remoto correspondente;
   - Caso contrário (túnel exclusivamente IPv6): faz *bind* no IP local de
     `a_ipv6`/`b_ipv6` (ou `a_llv6`/`b_llv6` com zona `%<iface>`) e envia para o
     par IPv6 correspondente.
4. **Marcação DSCP:** os datagramas UDP da sonda **DEVEM** usar **`DSCP 0`
   (*Best-Effort*)** por padrão (e não `CS6`), para medir fielmente a latência e
   a fila enfrentadas pelo tráfego real de dados dentro do túnel, enquanto os
   pacotes de controle do protocolo OSPF (`ospfd`/`ospf6d`) mantêm prioridade de
   controle de rede (`CS6`).

### 4.3 Formato binário do pacote e troca 3-Way (`PING` → `PONG` → `ACK`)

Cada mensagem da sonda possui tamanho fixo de **`72` bytes** em ordem de rede
(*big-endian*):

| Offset | Tamanho | Campo | Tipo | Descrição |
|---|---|---|---|---|
| `0` | `4 B` | `magic` | `[4]byte` | Constante ASCII `"ROSP"` (`0x524f5350`). |
| `4` | `1 B` | `version` | `uint8` | Versão do protocolo de sonda: `1`. |
| `5` | `1 B` | `msg_type` | `uint8` | `1` = `PING`, `2` = `PONG`, `3` = `ACK`. |
| `6` | `2 B` | `flags` | `uint16` | Bit `0` (`0x0001`): `init_clock_synced`; Bit `1` (`0x0002`): `resp_clock_synced`. Demais bits `0`. |
| `8` | `4 B` | `cycle_id` | `uint32` | Contador sequencial do ciclo de 15s da ponta iniciadora. |
| `12` | `4 B` | `seq` | `uint32` | Índice da amostra dentro da micro-rajada (`0`, `1`, `2`). |
| `16` | `16 B` | `tunnel_uuid` | `[16]byte` | Bytes binários RFC 9562 de `tunnel.uuid` (autentica pertinência ao túnel). |
| `32` | `8 B` | `t1_wall_ns` | `int64` | `CLOCK_REALTIME` (ns UTC) na transmissão do `PING` pelo iniciador. |
| `40` | `8 B` | `t2_wall_ns` | `int64` | `CLOCK_REALTIME` (ns UTC) na recepção do `PING` pelo respondedor. |
| `48` | `8 B` | `t3_wall_ns` | `int64` | `CLOCK_REALTIME` (ns UTC) na transmissão do `PONG` pelo respondedor. |
| `56` | `8 B` | `t4_wall_ns` | `int64` | `CLOCK_REALTIME` (ns UTC) na recepção do `PONG` pelo iniciador (enviado no `ACK`). |
| `64` | `8 B` | `aux_mono_ns` | `int64` | No `PONG`: tempo interno de processamento no respondedor ($\Delta_{\text{proc}} = T_{3,\text{mono}} - T_{2,\text{mono}}$). No `ACK`: $\text{RTT}_{\text{mono}}$ líquido calculado pelo iniciador. |

Qualquer datagrama recebido cujo tamanho seja diferente de `72` bytes, `magic != "ROSP"`,
`version != 1` ou `tunnel_uuid` divergente do `uuid` configurado para aquele
túnel **DEVE** ser descartado silenciosamente.

#### Regra de iniciação canônica e *failover* de sondagem

1. **Iniciador padrão (Ponta A):** em todo túnel `"p2p"`, a **Ponta A**
   (`meu_srvid == a_srvid`, menor `id` conforme `./specs/servers.md`) atua como
   iniciadora das micro-rajadas a cada `15s`, e a **Ponta B** (`b_srvid`) recebe
   todas as métricas prontas através do terceiro pacote (`ACK`), evitando
   duplicidade de sessões no túnel.
2. **Iniciação autônoma de contingência pela Ponta B:** caso a Ponta B esteja
   com a interface `UP` e fique por mais de **`22s`** sem receber um `ACK`
   válido da Ponta A, a Ponta B **DEVE** iniciar suas próprias trocas 3-way
   contra a Ponta A até que as rodadas iniciadas por A sejam restabelecidas.
   Ambos os lados respondem sempre a qualquer `PING` válido recebido.

#### Sequência de captura dos 4 carimbos

Seja $I$ o servidor iniciador da troca (normalmente A) e $R$ o servidor
respondedor (normalmente B):

```mermaid
sequenceDiagram
    participant I as Ponta I (Iniciadora, ex.: A)
    participant R as Ponta R (Respondedora, ex.: B)
    Note over I: Captura T1_mono, T1_wall e sync_I
    I->>R: 1. PING (cycle_id, seq, T1_wall, sync_I)
    Note over R: Recebe em T2_mono, T2_wall<br/>Prepara resposta em T3_mono, T3_wall<br/>proc_ns = T3_mono - T2_mono
    R->>I: 2. PONG (T1_wall, T2_wall, T3_wall, proc_ns, sync_I|sync_R)
    Note over I: Recebe em T4_mono, T4_wall<br/>RTT_mono = max(1000ns, (T4_mono - T1_mono) - proc_ns)<br/>Calcula d_I->R e d_R->I
    I->>R: 3. ACK (T1_wall..T4_wall, RTT_mono, sync_I|sync_R)
    Note over R: Valida (cycle_id, seq) recente<br/>Calcula os mesmos d_I->R e d_R->I
```

1. **Leitura simultânea de relógios em Go:** como `time.Now()` no runtime Go
   captura em uma única leitura o instante `CLOCK_REALTIME` (`UnixNano()`) e o
   contador `CLOCK_MONOTONIC` (`time.Since(...)`), o iniciador guarda em tabela
   local efêmera `(cycle_id, seq) -> T1_time` (expiração `2s`) para extrair
   `T4.Sub(T1)` pelo relógio monotônico sem jamais sofrer interferência de
   ajustes `step`/`slew` do NTP durante o voo do pacote.
2. **Desconto do tempo interno do respondedor:** no passo 2, $R$ mede
   $\Delta_{\text{proc}} = T_{3,\text{mono}} - T_{2,\text{mono}}$ (tipicamente
   poucos microssegundos; se $\Delta_{\text{proc}} < 0$ ou $> T_{4,\text{mono}} - T_{1,\text{mono}}$,
   trata-se como inválido e descarta-se a amostra). O RTT líquido em
   nanossegundos é:
   $$\text{RTT}_{\text{mono}} = (T_{4,\text{mono}} - T_{1,\text{mono}}) - \Delta_{\text{proc}}$$

### 4.4 Separação matemática `TX` / `RX` e guarda de sanidade NTP

A partir dos 4 carimbos de parede (`T1_wall`, `T2_wall`, `T3_wall`, `T4_wall`) e
de $\text{RTT}_{\text{mono}}$, define-se a assimetria aparente em nanossegundos:

$$\delta_{\text{wall}} = (T_{2,\text{wall}} - T_{1,\text{wall}}) - (T_{4,\text{wall}} - T_{3,\text{wall}})$$

Os atrasos unidirecionais candidatos (cuja soma é identicamente igual a
$\text{RTT}_{\text{mono}}$) são:

$$\tilde{d}_{I\to R} = \frac{\text{RTT}_{\text{mono}} + \delta_{\text{wall}}}{2}, \qquad \tilde{d}_{R\to I} = \frac{\text{RTT}_{\text{mono}} - \delta_{\text{wall}}}{2}$$

#### Verificação de sincronismo de relógio (`adjtimex`) e fallback determinístico

Cada servidor consulta no kernel Linux `unix.Adjtimex` antes de preencher sua
flag `clock_synced`: o relógio local é considerado **sincronizado** quando
`(timex.Status & unix.STA_UNSYNC) == 0` **e** `timex.Esterror <= 50000` (erro
estimado pelo daemon NTP/`chrony` `<= 50 ms`).

Aplicam-se as seguintes regras determinísticas (idênticas em $I$ e em $R$):

1. **Modo unidirecional ativo (relógios sincronizados e fisicamente coerentes):**
   se `init_clock_synced == true` **e** `resp_clock_synced == true` **e** ambos
   os candidatos respeitam o piso físico positivo de segurança de `5%` do RTT
   (com mínimo de `1.000 ns` = `1 µs`):
   $$\min(\tilde{d}_{I\to R},\; \tilde{d}_{R\to I}) \ge \max\!\left(1000\text{ ns},\; \left\lfloor \frac{\text{RTT}_{\text{mono}}}{20} \right\rfloor\right)$$
   então adotam-se os valores unidirecionais separados convertidos para
   microssegundos ($\lfloor \cdot / 1000 \rfloor$):
   $$d_{I\to R} = \left\lfloor \frac{\tilde{d}_{I\to R}}{1000} \right\rfloor, \qquad d_{R\to I} = \left\lfloor \frac{\tilde{d}_{R\to I}}{1000} \right\rfloor$$
2. **Fallback simétrico automático (proteção contra desvio NTP):** se qualquer
   ponta estiver sem sincronia NTP (`STA_UNSYNC`) **ou** se o desvio residual de
   relógio entre os servidores superar a latência física de um enlace curto
   (tornando um dos sentidos negativo ou inferior a `5%` do RTT), ambos os lados
   recaem automaticamente para a metade do RTT monotônico:
   $$d_{I\to R} = \left\lfloor \frac{\text{RTT}_{\text{mono}}}{2000} \right\rfloor, \qquad d_{R\to I} = \left\lfloor \frac{\text{RTT}_{\text{mono}}}{2000} \right\rfloor$$

> **Coerência global de menor caminho (Propriedade Telescópica de Johnson):**
> quando servidores operam com `chrony` sincronizado (`offset` sub-milissegundo)
> e todas as arestas permanecem estritamente positivas sem corte no piso, um
> pequeno erro residual constante de relógio $c_u$ em cada servidor $u$ soma
> $(c_v - c_u)$ em toda aresta $u \to v$. Ao longo de qualquer caminho
> $S = v_0 \to v_1 \to \dots \to v_k = D$ avaliado pelo algoritmo de Dijkstra no
> OSPF, os desvios intermediários se cancelam telescopicamentente:
> $$\sum_{i=0}^{k-1} \big(d^{\text{real}}_{v_i \to v_{i+1}} + c_{v_{i+1}} - c_{v_i}\big) = \sum_{i=0}^{k-1} d^{\text{real}}_{v_i \to v_{i+1}} + (c_D - c_S)$$
> Como $(c_D - c_S)$ é idêntico para todas as rotas candidatas entre $S$ e $D$,
> a ordenação dos caminhos no OSPF permanece matematicamente fiel à latência
> real unidirecional. **RECOMENDA-SE** manter `chrony` ativo em todos os
> servidores da malha.

---

## 5. Amostragem periódica (15s), média das menores latências e histerese

### 5.1 Ciclo de coleta de 15 em 15 segundos

1. **Disparo inicial imediato:** assim que o `railapp-ospf` detecta que um túnel
   elegível está operacional (`UP`), agenda a primeira micro-rajada em até
   `500ms`–`1500ms` (com *jitter* aleatório por túnel para evitar sincronização
   global de pacotes).
2. **Periodicidade em regime:** a cada **`15` segundos** (`probe_interval = 15`),
   executa-se uma micro-rajada composta por **`3` trocas 3-way** (`probe_burst = 3`)
   espaçadas por **`100ms`** entre si, com *timeout* de espera de **`1000ms`**
   por pacote.
3. **Consolidação da micro-rajada:**
   - Dentre as até `3` amostras válidas obtidas no ciclo atual, seleciona-se a
     **menor latência do ciclo** para cada sentido:
     $s_{\text{tx}}^{(t)} = \min_j d_{\text{tx}, j}^{(t)}$.
     Isso descarta imediatamente atrasos isolados de escalonamento de processo
     ou *rekey* criptográfico momentâneo dentro daquele segundo.
   - Se nenhuma das `3` tentativas do ciclo obtiver resposta válida, o ciclo é
     contabilizado como **falho** (`consecutive_failures++`).

### 5.2 Janela deslizante e média das menores latências

Cada servidor mantém localmente, para cada túnel ativo, um *buffer* circular das
amostras válidas de saída (`s_tx`) dos últimos **`W = 8` ciclos** (`2 minutos`
de histórico em ciclos de `15s`):

1. Se `consecutive_failures >= 2` (`30s` sem nenhuma resposta): esvazia o
   *buffer* circular e impõe imediatamente `target_cost = 65535` (seção 3.2).
2. Ao obter amostra válida no ciclo atual: zera `consecutive_failures = 0`,
   insere $s_{\text{tx}}^{(t)}$ no *buffer* circular (descartando a mais antiga
   se já houver `8` itens) e ordena uma cópia das $N$ amostras presentes
   ($1 \le N \le 8$) em ordem crescente: $L_{(1)} \le L_{(2)} \le \dots \le L_{(N)}$.
3. Seleciona as **$K = \min(3, N)$ menores amostras** da janela (`probe_best_k = 3`
   em `probe_window = 8`) e calcula sua **média aritmética inteira**:
   $$\bar{L}_{\text{tx},\mu s} = \left\lfloor \frac{1}{K} \sum_{i=1}^{K} L_{(i)} \right\rfloor$$
4. Aplica a fórmula da seção 3.1 sobre $\bar{L}_{\text{tx},\mu s}$ para obter o
   custo candidato $C_{\text{novo}} = \text{cost}(\bar{L}_{\text{tx},\mu s}) \in [1, 65534]$.

> **Comportamento dinâmico:** filtrar pelas `3` menores amostras dos últimos `8`
> ciclos ignora picos passageiros de fila na Internet (mantendo o custo OSPF
> ancorado na latência real de base de cada sentido), mas, se uma operadora
> comutar a rota óptica para um caminho mais longo (elevando o patamar mínimo de
> `15 ms` para `45 ms`), em até `6` ciclos (`90s`) todas as amostras antigas
> deixam o topo inferior da janela e o custo converge suavemente para o novo
> patamar.

### 5.3 Aplicação coerente por sentido e histerese (*anti-flapping*)

1. **Sentido aplicado localmente:**
   - Na **Ponta A**, `s_tx` corresponde a $d_{A\to B}$ e governa o custo da
     interface do túnel no servidor A;
   - Na **Ponta B**, `s_tx` corresponde a $d_{B\to A}$ e governa o custo da
     interface do túnel no servidor B;
   - Em caminhos simétricos o custo converge para valores equivalentes nos dois
     lados; em caminhos assimétricos cada roteador enxerga e anuncia em seu
     Router-LSA o custo real de transmitir no seu sentido.
2. **Regra de histerese antes de reconfigurar o FRR:**
   Seja $C_{\text{atual}}$ o custo atualmente aplicado na interface OSPF local e
   $C_{\text{novo}}$ o custo recém-calculado:
   - Se $C_{\text{atual}} == 65535$ ou $C_{\text{novo}} == 65535$: **aplica
     imediatamente** $C_{\text{novo}}$;
   - Se `ospf_cost > 0` estiver fixado manualmente em *override* administrativo
     (seção 9): aplica o valor fixo;
   - Caso contrário, **só atualiza o custo no FRR** quando a diferença atingir
     simultaneamente a variação percentual mínima (**`5%`**, `hysteresis_pct = 5`)
     e a variação absoluta mínima (**`4` pontos**, `hysteresis_min = 4`):
     $$|C_{\text{novo}} - C_{\text{atual}}| \ge \max\!\left(4,\; \left\lfloor \frac{C_{\text{atual}} \times 5}{100} \right\rfloor\right)$$
   - Quando a variação ficar abaixo desse limiar, $C_{\text{atual}}$ é mantido
     intacto no FRR, evitando inundação desnecessária de Router-LSAs e recálculos
     SPF em toda a malha a cada `15s`.

---

## 6. Elegibilidade de túneis, adjacências Point-to-Point e BFD

### 6.1 Flags por túnel (`ospfv2`, `ospfv3`, `bgp` em `./specs/tunnels.md`)

Todo manifesto de túnel em `/etc/railapp/tunnels/<name>.ini` declara (ou resolve
por padrão conforme `./specs/tunnels.md` seção 6.2) três booleanos independentes
de protocolos de roteamento:

- `ospfv2`: padrão **`true`** em túneis `"p2p"` com suporte IPv4 interno
  (`a_ipv4 != ""` e `b_ipv4 != ""`), forçado a `false` caso contrário;
- `ospfv3`: padrão **`true`** em túneis `"p2p"` com suporte IPv6 interno
  (`(a_ipv6 != "" && b_ipv6 != "") || (a_llv6 != "" && b_llv6 != "")`), forçado a
  `false` caso contrário;
- `bgp`: padrão **`false`** (reservado para especificação futura de BGP).

Um túnel participa do OSPFv2 no servidor local quando:
1. O servidor local é operacionalmente apto (`./specs/servers.md` seção 8.2);
2. O túnel pertence ao servidor local (`a_srvid == meu_srvid` ou
   `b_srvid == meu_srvid`), é operacionalmente apto (`./specs/tunnels.md` seção
   9.2), sua interface existe no kernel e `tunnel.ospfv2 == true`;
3. Se `tunnel.type == "direct4"`, cumpre a condição anti-recursão da seção 7.2.3
   (o `vlink` ancorado não sustenta nenhum túnel encapsulado ativo).

As mesmas três condições (trocando `ospfv2` por `ospfv3` e `direct4` por
`direct6`) governam a participação no OSPFv3.

### 6.2 Topologia de interface OSPF (`point-to-point`)

1. **Túneis encapsulados (`layer == "l3"` e `layer == "l2"` com `kind == "p2p"`):**
   - **Todos** os túneis encapsulados ponto-a-ponto — incluindo túneis L3 puros
     (`wireguard*`, `gre*`, `ipip4`, `sit4`, `ip6tnl`, `esp*`, `ipsec-natt*`,
     `openvpn-*`, `bareudp*`, `fou*`/`gue*`) e túneis L2 ponto-a-ponto roteados
     (`gretap*`, `vxlan4/6`, `geneve4/6`, `eoip*`, `erspan*`, `l2tp*`, `macsec`)
     — **DEVEM** ser configurados explicitamente no FRR com:
     - `ip ospf network point-to-point` (quando `ospfv2 == true`);
     - `ipv6 ospf6 network point-to-point` (quando `ospfv3 == true`).
   - Configurar `point-to-point` em interfaces L2 ponto-a-ponto como `gretap*` e
     `vxlan4/6` é obrigatório porque o kernel Linux expõe a flag `BROADCAST` em
     interfaces Ethernet virtuais, o que faria o FRR assumir rede *broadcast* e
     aguardar `40s` de eleição de DR/BDR desnecessariamente.
2. **Adjacências diretas sem encapsulamento (`direct4` / `direct6`):**
   - Se a interface física local (`a_interface` / `b_interface`) for utilizada
     por **apenas um único** registro `direct*` ativo no servidor local, usa
     `point-to-point`;
   - Se múltiplos registros `direct*` ativos no mesmo servidor compartilharem a
     mesma `interface` em uma sub-rede multi-acesso (ex.: `3` ou mais servidores
     na mesma VLAN `/24` ou `/64`), o `railapp-ospf` configura a interface como
     `broadcast` (pois o protocolo OSPF não suporta `> 2` vizinhos simultâneos na
     mesma interface em modo `point-to-point`), aplicando na interface o menor
     custo medido entre os pares diretos ativos daquela LAN.
3. **Segmentos multicast (`kind == "mcast"`):** possuem `ospfv2 == false` e
   `ospfv3 == false`, nunca formando adjacência OSPF sobre a interface VXLAN.

### 6.3 Área, `router-id`, Timers OSPF, MTU e BFD

| Parâmetro | Valor normativo | Regra |
|---|---|---|
| **`router-id`** | `server.lo4` (ex.: `169.254.252.1`) | Obrigatório e idêntico em `router ospf` e `router ospf6`. |
| **Área OSPF** | `0.0.0.0` (Backbone) | Única área utilizada em todas as interfaces OSPF na v1. |
| **OSPF `hello-interval`** | `5` segundos | Padrão nas interfaces OSPF (configurável em `ospf.ini`). |
| **OSPF `dead-interval`** | `20` segundos | `4 × hello-interval` (configurável em `ospf.ini`). |
| **Verificação de MTU** | **Ativa** *(sem `mtu-ignore`)* | Como `tunnels.md` garante `mtu` simétrico nas duas pontas, manter a checagem nativa de MTU no DBD previne *blackholes* silenciosos por divergência de configuração. |
| **BFD (`bfdd`)** | **Habilitado por padrão** | `ip ospf bfd` + `ip ospf bfd profile railapp-fast` e `ipv6 ospf6 bfd profile railapp-fast`. |
| **Perfil BFD `railapp-fast`** | `300 ms × 3` (`~0,9s`) | `transmit-interval 300`, `receive-interval 300`, `detect-multiplier 3` (`echo-mode` desativado para compatibilidade universal em túneis L3). |

---

## 7. Política estrita de rotas permitidas e proteção anti-loop de *underlay*

### 7.1 Conjunto fechado de rotas permitidas (*Allowlist*)

O OSPF na malha RailApp opera em modelo *default-deny*: **somente** as três
categorias de rotas abaixo podem ser anunciadas na LSDB ou instaladas na tabela
de roteamento do kernel (FIB) a partir do OSPF:

1. **Rotas naturais das interfaces OSPF ativas:**
   - **OSPFv2:** sub-redes `/30` dos túneis encapsulados dentro de
     `169.254.0.0/16` (excluindo `169.254.252.0/22`) e sub-redes `lan4` de
     enlaces `direct4` autorizados pela seção 7.2.3;
   - **OSPFv3:** sub-redes ULA `/126` dos túneis encapsulados dentro de
     `fd00:169:254::/64` e sub-redes `lan6` de enlaces `direct6` autorizados
     pela seção 7.2.3.
2. **IPs determinísticos de Loopback dos servidores (`./specs/servers.md`):**
   - **OSPFv2:** exclusivamente endereços `/32` pertencentes ao bloco reservado
     **`169.254.252.0/22`** (`server.lo4/32`);
   - **OSPFv3:** exclusivamente endereços `/128` pertencentes ao bloco reservado
     **`fd00:169:254:255::/64`** (`server.lo6/128`).
   - **Proteção obrigatória da interface `lo`:** como links do tipo `loopback4` e
     `loopback6` (`./specs/vlinks.md` seção 5.3) alocam endereços IP **públicos**
     (`bind`) na interface `lo` do Linux, o `railapp-ospf` **NÃO DEVE** habilitar
     `ip ospf area 0.0.0.0` ou `ipv6 ospf6 area 0.0.0.0` diretamente na
     interface `lo` de modo irrestrito (o que anunciaria todos os IPs secundários
     públicos de `lo` no Router-LSA/Intra-Area-Prefix-LSA!). Em vez disso:
     - No OSPFv2 (como o `ospfd` do FRR ignora `169.254.0.0/16` RFC 3927 em
       `redistribute connected` e veda misturar `network ... area` com
       `ip ospf area` por interface), `lo4/32` **DEVE** entrar via
       `interface lo` com `ip ospf area 0.0.0.0 <lo4>` combinado a
       `passive-interface default` (que no FRR seleciona **apenas** o endereço
       exato `<lo4>/32` como *Stub Network* intra-área no Router-LSA, sem expor
       `127.0.0.1/8` nem IPs secundários de `lo`);
     - No OSPFv3 (que no FRR ativa por interface inteira e não por comando
       `network`), `lo6/128` **DEVE** ser injetado via `redistribute connected route-map RAILAPP_OSPF6_EXPORT`
       (filtrando exatamente `<lo6>/128`), mantendo a interface `lo` fora de
       `ipv6 ospf6 area` para jamais vazar `::1/128` nem IPs públicos de
       `loopback6`.
3. **Redes privadas conectadas em `10.128.0.0/9` (somente OSPFv2 nesta versão):**
   - Sub-redes IPv4 diretamente conectadas ao kernel local pertencentes ao bloco
     **`10.128.0.0/9`** (`10.128.0.0` a `10.255.255.255`, comprimento de prefixo
     `/9` a `/32`) em interfaces operacionalmente **`UP`** (ignorando interfaces
     `DOWN` / `NO-CARRIER` marcadas como `linkdown` pelo kernel/Zebra; suportando
     nativamente endereços *Anycast* repetidos entre servidores, como `/32` em
     `lo` ou *bridges* públicas ativas, que convergem pelo menor custo de
     latência) são compartilhadas via
     `redistribute connected metric-type 1 metric 1 route-map RAILAPP_OSPF4_EXPORT`.
   - **Obrigatoriedade de `metric-type 1` (`E1`):** a redistribuição **DEVE**
     usar `metric-type 1` (External Type 1) e **NÃO** o padrão `metric-type 2`
     (`E2`) do FRR, garantindo que o custo OSPF somado dos túneis até o servidor
     de destino seja integralmente contabilizado na métrica da rota.
   - **Passividade das interfaces `10.128.0.0/9`:** interfaces de *workloads*
     (ex.: `br-*`, `docker*`, VLANs de aplicação) **NÃO DEVEM** enviar nem
     aceitar pacotes OSPF Hello (`passive-interface default`, liberando
     `no passive-interface <iface>` unicamente para as interfaces de túnel OSPF).
   - **Bloqueio das demais redes:** `0.0.0.0/0`, `::/0`, `10.0.0.0/9`,
     `172.16.0.0/12`, `192.168.0.0/16`, `100.64.0.0/10` e quaisquer prefixos
     IPv6 fora de `fd00:169:254::/48` (salvo `direct6` elegível) **DEVEM** ser
     bloqueados.

### 7.2 Proibição explícita de sub-redes de links (*Underlay Anti-Loop Policy*)

#### 7.2.1 O problema do *loop* recursivo de túnel

Todo túnel encapsulado (`wireguard*`, `gre*`, `vxlan*`, `ipip*`, `esp*`, etc.)
envia pacotes cifrados/encapsulados pelo kernel Linux rumo ao endereço externo
(`endpoint`) do par remoto a partir do endereço local (`bind`/`local`) sobre o
`vlink` subjacente. Se o OSPF anunciar ou instalar qualquer rota cobrindo o IP
público/privado de `address`, `local`, `bind`, `endpoint` ou `gateway` de um
link apontando **para dentro de um túnel OSPF**, o kernel passa a encapsular os
próprios pacotes externos do túnel dentro dele mesmo (ou de outro túnel que
depende dele), causando queda instantânea do túnel, remoção da rota, subida do
túnel e *flapping* perpétuo em toda a malha.

#### 7.2.2 Construção determinística da *Underlay Blocklist*

Em toda reconciliação, o `railapp-ospf` **DEVE** construir dois conjuntos de
prefixos estritamente proibidos — `FORBIDDEN_V4` e `FORBIDDEN_V6` — reunindo, sem
duplicatas e em ordem canônica:

1. **De todos os arquivos `/etc/railapp/vlinks/*.ini` do servidor local**
   (inclusive links com `status == "off"`, pois o IP ainda pode existir na NIC do
   kernel, excetuando-se apenas a sub-rede `local` de um `vlink` `lan4`/`lan6`
   que satisfaça integralmente a regra 7.2.3):
   - A sub-rede CIDR de rede normalizada de `vlink.local` (`<net>/<plen>`,
     bloqueando qualquer rota igual ou mais específica: `ge <plen> le 32` no IPv4
     e `ge <plen> le 128` no IPv6, **além de** `<ip_local>/32` ou `/128`);
   - `vlink.bind/32` (ou `/128`), quando não vazio;
   - `vlink.endpoint/32` (ou `/128`), quando não vazio;
   - `vlink.gateway/32` (ou `/128`), quando não vazio.
2. **De `/etc/railapp/server.ini` e de todos os `/etc/railapp/servers/*.ini`:**
   - Cada literal IPv4 presente na lista CSV `server.address` → `<ipv4>/32`;
   - Cada literal IPv6 presente na lista CSV `server.address` → `<ipv6>/128`;
   - Quando um item de `server.address` for FQDN DNS já resolvido em cache local,
     seus endereços `A`/`AAAA` conhecidos também entram como `/32` e `/128`.
3. **De todos os arquivos `/etc/railapp/tunnels/*.ini`:**
   - As sub-redes normalizadas de `a_local` e `b_local` (`ge <plen> le 32` /
     `le 128`, salvo `direct4`/`direct6` isentos pela regra 7.2.3);
   - Todos os IPs não vazios de `a_bind`, `b_bind`, `a_endpoint`, `b_endpoint`,
     `a_gateway` e `b_gateway` como `/32` ou `/128`.

#### 7.2.3 Precedência sobre `10.128.0.0/9` e regra para `direct4` / `direct6`

1. **Precedência absoluta do bloqueio (`DENY FIRST`):** caso um servidor utilize
   um `vlink` (`nat4`, `dnat4`, `loopback4` ou `lan4` que sustente túnel
   encapsulado) cujo endereço `local`, `bind`, `endpoint` ou `gateway` pertença
   à faixa `10.128.0.0/9` (ex.: `local=10.140.0.10/24`), a regra de bloqueio em
   `FORBIDDEN_V4` **DEVE** preceder a permissão de `10.128.0.0/9`, impedindo
   terminantemente seu compartilhamento no OSPF.
2. **Regra de exclusão mútua em `direct4` / `direct6`:**
   - Em enlaces `direct4` e `direct6` (`layer == "native"`), não existe cabeçalho
     de encapsulamento externo: a sub-rede `vlink.local` (`lan4`/`lan6`) é a
     própria rota natural OSPF entre os servidores na LAN.
   - Entretanto, se **qualquer** túnel encapsulado ativo (`layer != "native"`,
     `status == "on"`) no servidor local ou remoto referenciar o mesmo `vlink`
     (`vlink_uuid` ou `interface`), aquela sub-rede `lan4`/`lan6` passa a atuar
     como *underlay* de túnel encapsulado: o `railapp-ospf` **DEVE** manter a
     sub-rede em `FORBIDDEN_V4`/`FORBIDDEN_V6`, suprimir o OSPF no enlace
     `direct*` conflitante e registrar aviso explícito no log.

#### 7.2.4 Dupla barreira obrigatória no FRRouting (Exportação + FIB/Zebra)

Como no protocolo OSPF todos os roteadores de uma mesma área compartilham LSAs
idênticos na LSDB, filtrar apenas na origem não protege um servidor caso outro nó
da malha anuncie indevidamente um prefixo proibido. Portanto, a política
anti-loop **DEVE** ser aplicada simultaneamente em **duas camadas**:

1. **Barreira 1 — Origem/Exportação (`ospfd` e `ospf6d`):**
   - OSPF nunca é ativado nas interfaces físicas de `vlinks` de túneis
     encapsulados (`passive-interface default`);
   - Os `route-maps` `RAILAPP_OSPF4_EXPORT` e `RAILAPP_OSPF6_EXPORT` avaliam
     primeiro (`seq 10`) `match ip address prefix-list RAILAPP_FORBIDDEN_V4` →
     `deny`, antes de qualquer regra `permit` (`seq 20+`), encerrando com `deny`
     explícito final (`seq 999`).
2. **Barreira 2 — Instalação no Kernel Linux (`zebra`):**
   - Configura-se no `zebra`:
     - `ip protocol ospf route-map RAILAPP_ZEBRA_OSPF4_IN`
     - `ipv6 protocol ospf6 route-map RAILAPP_ZEBRA_OSPF6_IN`
   - Esses `route-maps` de entrada na FIB:
     - **Negam (`seq 10`):** qualquer prefixo contido em `RAILAPP_FORBIDDEN_V4` /
       `RAILAPP_FORBIDDEN_V6` (protegendo todos os IPs públicos/privados de
       links e `server.address` locais e remotos);
     - **Permitem (`seq 20`):** exclusivamente `169.254.0.0/16` (`le 32`),
       `10.128.0.0/9` (`le 32`) e sub-redes `direct4` autorizadas (no IPv4), e
       `fd00:169:254::/48` (`le 128`) e sub-redes `direct6` autorizadas (no IPv6);
     - **Negam (`seq 999`):** todo o restante (incluindo `0.0.0.0/0` e `::/0`).
   - Dessa forma, é **estruturalmente impossível** o daemon OSPF instalar no
     kernel Linux uma rota que aponte tráfego de *underlay* para dentro de um
     túnel.

---

## 8. Considerações e recomendações operacionais para a malha RailApp

### 8.1 Parâmetros de kernel Linux (`sysctl`) obrigatórios

Para que o roteamento OSPF unidirecional funcione sem descarte silencioso de
pacotes em trânsito, o `railapp-ospf` **DEVE** reconciliar idempotentemente no
kernel Linux:

1. **Encaminhamento IP ativo:**
   - `net.ipv4.ip_forward = 1`
   - `net.ipv6.conf.all.forwarding = 1`
2. **Desativação de *Strict Reverse-Path Filtering* (`rp_filter`) nos túneis:**
   - Como os custos OSPF são medidos **unidirecionalmente** em cada sentido, é
     perfeitamente legítimo e esperado que o tráfego `Servidor A → Servidor B`
     saia pelo túnel `wge-001a-002a` enquanto o tráfego de volta `Servidor B → Servidor A`
     retorne por outro túnel (`wge-001b-002b`) ou via um terceiro servidor `005`
     de menor latência reversa!
   - Se `rp_filter == 1` (*strict mode*) estiver ativo nas interfaces de túnel,
     o kernel Linux **descarta silenciosamente** os pacotes que chegam por um
     túnel diferente daquele usado na saída.
   - Portanto, o `railapp-ospf` **DEVE** aplicar `net.ipv4.conf.<iface>.rp_filter = 0`
     em todas as interfaces de túnel OSPF e garantir `net.ipv4.conf.all.rp_filter`
     em `0` ou `2` (*loose mode*, caso estivesse `1`, ajustando `all.rp_filter = 2`
     ou `0` conforme necessário para que o valor efetivo `max(all, iface)` nas
     interfaces de túnel seja `0`, ou definindo `all.rp_filter = 0` preservando
     `rp_filter` individual nas interfaces WAN se desejado — especificamente no
     Linux `effective_rp_filter = max(conf.all.rp_filter, conf.<iface>.rp_filter)`,
     logo `net.ipv4.conf.all.rp_filter = 0` é **obrigatório** para desativar
     `rp_filter` nas interfaces de túnel!).
3. **Hash ECMP de camada 4 e diagnóstico ICMP:**
   - `net.ipv4.fib_multipath_hash_policy = 1` e
     `net.ipv6.fib_multipath_hash_policy = 1` (distribui fluxos ECMP por tupla L4
     `src/dst IP + proto + ports`, evitando reordenação de pacotes TCP/QUIC caso
     dois túneis empatem no mesmo inteiro de custo);
   - `net.ipv4.icmp_errors_use_inbound_ifaddr = 1` (permite que `traceroute`
     exiba o IP `/30` exato do túnel de entrada em cada salto da malha).

### 8.2 Ajuste de TCP MSS (*MSS Clamping* para PMTU)

Como redes privadas conectadas em `10.128.0.0/9` (por exemplo, containers Docker
com `MTU = 1500`) originam conexões TCP que atravessam túneis encapsulados de
menor MTU (`1440` em `wireguard4`, `1420` em `wireguard6`, `1396` em
`ipsec-natt6`), e filtros de containers ou aplicações por vezes bloqueiam
mensagens ICMP *Fragmentation Needed* / *Packet Too Big*:

- **RECOMENDA-SE** que o `railapp-ospf` (quando `mss_clamp = true`, padrão
  `true`) mantenha uma tabela isolada `nftables` (`table inet railapp_ospf`) que
  aplique `tcp flags syn / syn,rst tcp option maxseg size set rt mtu` nos pacotes
  `forward` que entram ou saem pelas interfaces de túnel RailApp (`wge-*`,
  `wgx-*`, `gre-*`, etc.), garantindo negociação automática de MSS exata sem
  fragmentação e sem interferir nas tabelas `iptables`/`nftables` do Docker.

### 8.3 Atualização cirúrgica de custos vs. Reconciliação estrutural

Para evitar perturbações no daemon FRR:

1. **Mudanças estruturais** (adição/remoção de túneis, mudança em `vlinks`,
   `servers` ou `ospf.ini`): o `railapp-ospf` regenera a configuração gerenciada
   e aplica de forma declarativa sem reiniciar `ospfd`/`ospf6d` (via
   `/usr/lib/frr/frr-reload.py --reload` quando disponível ou comandos
   diferenciais via `vtysh`).
2. **Mudanças exclusivas de custo de latência** (após aprovação na histerese da
   seção 5.3): o `railapp-ospf` executa **apenas** a alteração direta do custo da
   interface via `vtysh`:
   ```text
   vtysh -c "configure terminal" -c "interface <iface>" -c "ip ospf cost <cost>" -c "ipv6 ospf6 cost <cost>"
   ```
   Essa operação é instantânea no FRR, atualiza apenas o Router-LSA local e
   **jamais reinicia** sessões OSPF ou BFD.
3. **Drenagem graciosa (*Graceful Shutdown*) e *Startup Overload*:**
   - Na subida inicial do `ospfd`, configura-se `max-metric router-lsa on-startup 15`
     para aguardar a primeira rodada de medição de latência dos túneis antes de
     atrair tráfego em trânsito;
   - Ao receber `SIGTERM` para parada do `railapp-ospf` (ou manutenção do nó), o
     daemon **PODE** emitir `max-metric router-lsa administrative` por `2s` antes
     de encerrar, permitindo convergência sem perda de pacotes pelos nós vizinhos.

---

## 9. Manifesto local opcional (`/etc/railapp/ospf.ini`)

O funcionamento do `railapp-ospf` é **100% automático (*zero-config*)**: se o
arquivo `/etc/railapp/ospf.ini` não existir, todos os parâmetros assumem seus
valores padrão normativos. Quando presente, `/etc/railapp/ospf.ini` usa o mesmo
formato plano (*sectionless*) e tolerante a falhas de `./specs/vlinks.md`:

```ini
# Configuracao local opcional do subsistema OSPF (valores padrao ilustrados)
status=on
ospfv2=on
ospfv3=on
bfd=on
overload=off
mss_clamp=on
probe_port=48101
probe_interval=15
probe_burst=3
probe_window=8
probe_best_k=3
hysteresis_pct=5
hysteresis_min=4
hello_interval=5
dead_interval=20
bfd_tx_ms=300
bfd_rx_ms=300
bfd_mult=3
```

### 9.1 Propriedades de `/etc/railapp/ospf.ini` (18 campos, sem `null`)

| Propriedade | Tipo JSON | Padrão | Faixa / Valores válidos | Descrição |
|---|---|---|---|---|
| `status` | `string` | `"on"` | `"on"`, `"off"` | Habilita ou desativa globalmente a gerência OSPF neste servidor. |
| `ospfv2` | `boolean` | `true` | booleano (`.ini`: `on`/`off`/`true`/`false`/`1`/`0`) | Habilita a instância IPv4 (`ospfd`). |
| `ospfv3` | `boolean` | `true` | booleano | Habilita a instância IPv6 (`ospf6d`). |
| `bfd` | `boolean` | `true` | booleano | Habilita integração com `bfdd` nas interfaces OSPF. |
| `overload` | `boolean` | `false` | booleano | Quando `true`, anuncia *Max-Metric* (`65535`) para drenar tráfego de trânsito deste servidor. |
| `mss_clamp` | `boolean` | `true` | booleano | Ajusta TCP MSS ao PMTU nas interfaces de túnel via `nftables`. |
| `probe_port` | `number` (int) | `48101` | `1024` a `65535` *(exceto `48100`)* | Porta UDP interna dos pacotes `PING`/`PONG`/`ACK` nos túneis. |
| `probe_interval` | `number` (int) | `15` | `5` a `300` (segundos) | Intervalo entre micro-rajadas de coleta de latência. |
| `probe_burst` | `number` (int) | `3` | `1` a `10` | Quantidade de pacotes 3-way por micro-rajada. |
| `probe_window` | `number` (int) | `8` | `1` a `60` | Tamanho da janela deslizante de ciclos armazenados. |
| `probe_best_k` | `number` (int) | `3` | `1` a `probe_window` | Quantidade das menores amostras da janela usadas na média. |
| `hysteresis_pct` | `number` (int) | `5` | `0` a `50` (%) | Variação percentual mínima exigida para atualizar o custo OSPF (`0` desativa histerese percentual). |
| `hysteresis_min` | `number` (int) | `4` | `0` a `1000` (pontos) | Variação absoluta mínima em pontos exigida para atualizar o custo OSPF. |
| `hello_interval` | `number` (int) | `5` | `1` a `60` (segundos) | `hello-interval` OSPF nas interfaces de túnel. |
| `dead_interval` | `number` (int) | `20` | `2` a `240` (`> hello_interval`) | `dead-interval` OSPF nas interfaces de túnel (se `<= hello_interval`, impõe `4 * hello_interval`). |
| `bfd_tx_ms` | `number` (int) | `300` | `50` a `5000` (ms) | Intervalo mínimo de transmissão BFD. |
| `bfd_rx_ms` | `number` (int) | `300` | `50` a `5000` (ms) | Intervalo mínimo de recepção BFD. |
| `bfd_mult` | `number` (int) | `3` | `2` a `20` | Multiplicador de detecção de falha BFD. |

*(Adicionalmente, em `/etc/railapp/tunnels/<name>.ini`, implementações **PODEM**
aceitar a chave opcional `a_ospf_cost` / `b_ospf_cost` ou `ospf_cost` local se
especificada futuramente; nesta versão v0.1 todo túnel ativo usa medição
automática de latência.)*

---

## 10. Modelo de configuração gerada no FRRouting (`/etc/frr/`)

1. **Posse declarativa integral do FRR e backup de legado:**
   - O `railapp-ospf` assume posse exclusiva e integral de `/etc/frr/daemons` e
     `/etc/frr/frr.conf` (permissão `0640`, `frr:frr`), removendo quaisquer
     configurações legadas anteriores (como `router babel`, interfaces antigas,
     prefixos `2001:db8::/32` ou diretivas `debug zebra packet/kernel`);
   - Na primeira execução em que `/etc/frr/frr.conf` não contiver o cabeçalho
     gerenciado `# Managed by railapp-ospf` e `/etc/frr/frr.conf.pre-railapp.bak`
     ainda não existir, o daemon **DEVE** preservar uma cópia única de segurança
     em `/etc/frr/frr.conf.pre-railapp.bak`;
   - Em `/etc/frr/daemons`, garante `zebra=yes`, `ospfd=yes`, `ospf6d=yes`,
     `bfdd=yes` e `babeld=no` (mantendo `bgpd=no` enquanto `server.asn == 0`),
     com `frr.service` habilitado e ativo no `systemd`, além de sincronização de
     relógio via `chrony` ativa no sistema operacional.
2. **Exemplo canônico renderizado para o servidor `001` (`lo4 = 169.254.252.1`,
   `lo6 = fd00:169:254:255::1`, WAN `198.18.1.3/27` gw `198.18.1.1` e IPv6
   `2001:db8:1a01:4001::3/64`, com túnel `wge-001a-002a` medido em `12,8 ms` TX
   → `cost 3276`):**

```text
frr defaults traditional
hostname cloud01.example.net
service integrated-vtysh-config
!
bfd
 profile railapp-fast
  detect-multiplier 3
  transmit-interval 300
  receive-interval 300
  no echo-mode
 exit
exit
!
! --- BARREIRA DE BLOQUEIO DE UNDERLAY (IPv4) ---
ip prefix-list RAILAPP_FORBIDDEN_V4 seq 10 permit 198.18.1.0/27 le 32
ip prefix-list RAILAPP_FORBIDDEN_V4 seq 11 permit 198.18.1.3/32
ip prefix-list RAILAPP_FORBIDDEN_V4 seq 12 permit 198.18.1.1/32
ip prefix-list RAILAPP_FORBIDDEN_V4 seq 20 permit 198.18.2.64/28 le 32
ip prefix-list RAILAPP_FORBIDDEN_V4 seq 21 permit 198.18.2.78/32
ip prefix-list RAILAPP_FORBIDDEN_V4 seq 22 permit 198.18.2.65/32
! (... demais prefixos local/bind/endpoint/gateway/address de todos os nos ...)
!
! --- ALLOWLIST DE EXPORTACAO E FIB (IPv4) ---
ip prefix-list RAILAPP_EXPORT_V4 seq 10 permit 169.254.252.1/32
ip prefix-list RAILAPP_EXPORT_V4 seq 20 permit 10.128.0.0/9 le 32
!
ip prefix-list RAILAPP_FIB_ALLOW_V4 seq 10 permit 169.254.0.0/16 le 32
ip prefix-list RAILAPP_FIB_ALLOW_V4 seq 20 permit 10.128.0.0/9 le 32
!
route-map RAILAPP_OSPF4_EXPORT deny 10
 match ip address prefix-list RAILAPP_FORBIDDEN_V4
exit
route-map RAILAPP_OSPF4_EXPORT permit 20
 match ip address prefix-list RAILAPP_EXPORT_V4
exit
route-map RAILAPP_OSPF4_EXPORT deny 999
exit
!
route-map RAILAPP_ZEBRA_OSPF4_IN deny 10
 match ip address prefix-list RAILAPP_FORBIDDEN_V4
exit
route-map RAILAPP_ZEBRA_OSPF4_IN permit 20
 match ip address prefix-list RAILAPP_FIB_ALLOW_V4
exit
route-map RAILAPP_ZEBRA_OSPF4_IN deny 999
exit
!
! --- BARREIRA DE BLOQUEIO DE UNDERLAY E ALLOWLIST (IPv6) ---
ipv6 prefix-list RAILAPP_FORBIDDEN_V6 seq 10 permit 2001:db8:1a01:4001::/64 le 128
ipv6 prefix-list RAILAPP_FORBIDDEN_V6 seq 11 permit 2001:db8:1a01:4001::3/128
ipv6 prefix-list RAILAPP_FORBIDDEN_V6 seq 12 permit 2001:db8:1a01:4001::1/128
! (... demais prefixos IPv6 de vlinks e servers ...)
!
ipv6 prefix-list RAILAPP_EXPORT_V6 seq 10 permit fd00:169:254:255::1/128
!
ipv6 prefix-list RAILAPP_FIB_ALLOW_V6 seq 10 permit fd00:169:254::/48 le 128
!
route-map RAILAPP_OSPF6_EXPORT deny 10
 match ipv6 address prefix-list RAILAPP_FORBIDDEN_V6
exit
route-map RAILAPP_OSPF6_EXPORT permit 20
 match ipv6 address prefix-list RAILAPP_EXPORT_V6
exit
route-map RAILAPP_OSPF6_EXPORT deny 999
exit
!
route-map RAILAPP_ZEBRA_OSPF6_IN deny 10
 match ipv6 address prefix-list RAILAPP_FORBIDDEN_V6
exit
route-map RAILAPP_ZEBRA_OSPF6_IN permit 20
 match ipv6 address prefix-list RAILAPP_FIB_ALLOW_V6
exit
route-map RAILAPP_ZEBRA_OSPF6_IN deny 999
exit
!
! --- FILTRO ZEBRA -> KERNEL FIB ---
ip protocol ospf route-map RAILAPP_ZEBRA_OSPF4_IN
ipv6 protocol ospf6 route-map RAILAPP_ZEBRA_OSPF6_IN
!
! --- INTERFACES DE TUNEL OSPF ---
interface lo
 ip ospf area 0.0.0.0 169.254.252.1
exit
interface wge-001a-002a
 ip ospf area 0.0.0.0
 ip ospf network point-to-point
 ip ospf hello-interval 5
 ip ospf dead-interval 20
 ip ospf cost 3276
 ip ospf bfd
 ip ospf bfd profile railapp-fast
 ipv6 ospf6 area 0.0.0.0
 ipv6 ospf6 network point-to-point
 ipv6 ospf6 hello-interval 5
 ipv6 ospf6 dead-interval 20
 ipv6 ospf6 cost 3276
 ipv6 ospf6 bfd profile railapp-fast
exit
!
! --- INSTANCIAS OSPF ---
router ospf
 ospf router-id 169.254.252.1
 passive-interface default
 no passive-interface wge-001a-002a
 max-metric router-lsa on-startup 15
 redistribute connected metric-type 1 metric 1 route-map RAILAPP_OSPF4_EXPORT
exit
!
router ospf6
 ospf6 router-id 169.254.252.1
 redistribute connected route-map RAILAPP_OSPF6_EXPORT
exit
!
```

*(Nota sobre `redistribute connected` em `ospf6d`: no FRR OSPFv3, rotas
redistribuídas por `redistribute connected` utilizam `External-Prefix-LSA` com
métrica tipo 1 por padrão quando configuradas ou via `set metric-type type-1` no
`route-map RAILAPP_OSPF6_EXPORT`; o gerador **DEVE** incluir explicitamente
`set metric-type type-1` e `set metric 1` em ambos os `route-maps` de
exportação.)*

---

## 11. Arquitetura Go (`railapp-ospf`), Estado Local e CLI

### 11.1 Estrutura de pacotes e binários (`./specs/go-standard.md`)

1. **`./pkg/ospf/`:** carregador de `/etc/railapp/ospf.ini`, motor de sonda UDP
   3-way (`probe`), filtro estatístico e histerese (`cost`), compilador da
   *Underlay Blocklist* e renderizador/controlador FRR (`frr`).
2. **`./apps/railapp-ospf/`:** daemon em primeiro plano supervisionado por
   `systemd`, inicializado com `lhident.Initialize()` (`DATADIR=/var/lib/railapp/ospf`,
   `WORKSPACE=railapp`, `AGENT_NAME=railapp-ospf`), aceitando `SIGHUP` para
   reconciliação imediata após alterações em `/etc/railapp/`.
3. **Subcomandos em `./apps/railappctl/`:**
   - `railappctl ospf status` — exibe em JSON (ou tabela `--pretty`) o resumo da
     instância, sincronia NTP local, custos `tx_cost`/`rx_cost` e latências de
     cada túnel a partir de `/run/railapp/ospf-state.json`;
   - `railappctl ospf neighbors` — consulta vizinhos OSPFv2, OSPFv3 e BFD no FRR;
   - `railappctl ospf routes` — lista as rotas OSPF instaladas e valida ausência
     de vazamento de *underlay*;
   - `railappctl ospf render` — imprime no `stdout` a configuração FRR gerada sem
     aplicá-la (*dry-run* de auditoria).

### 11.2 Esquema JSON estrito de estado em runtime (`/run/railapp/ospf-state.json`)

Gravado atomicamente a cada ciclo de `15s` (permissão `0644`), sem nenhum campo
`null`:

```json
{
  "updated_at": "2026-11-28T11:30:00Z",
  "srvid": "001",
  "router_id": "169.254.252.1",
  "clock_synced": true,
  "clock_esterror_us": 420,
  "ospfv2_enabled": true,
  "ospfv3_enabled": true,
  "bfd_enabled": true,
  "overload": false,
  "forbidden_v4_count": 28,
  "forbidden_v6_count": 21,
  "tunnels": {
    "wge-001a-002a": {
      "name": "wge-001a-002a",
      "peer_srvid": "002",
      "role": "a",
      "ospfv2": true,
      "ospfv3": true,
      "network_type": "point-to-point",
      "mode": "one-way",
      "samples_count": 8,
      "consecutive_failures": 0,
      "rtt_min_us": 25410,
      "tx_best_avg_us": 12798,
      "rx_best_avg_us": 12612,
      "calculated_cost": 3276,
      "applied_cost": 3276,
      "last_probe_at": "2026-11-28T11:30:00Z"
    }
  }
}
```

Valores de `"mode"` por túnel: `"unmeasured"` (ainda em `65535`), `"one-way"`
(separação `TX`/`RX` ativa com relógios sincronizados), `"symmetric-fallback"`
(`RTT_mono / 2` aplicado pela guarda NTP da seção 4.4) ou `"degraded"` (`65535`
por falha consecutiva de sondas).

### 11.3 Unidade `systemd` (`railapp-ospf.service`)

Em conformidade com `./specs/go-standard.md` seção 5:

```ini
[Unit]
Description=RailApp Latency-Based OSPF & BFD Controller (railapp-ospf)
Documentation=https://github.com/patrickbrandao/go-loghub-ident
After=network-online.target railapp-kvsync.service railapp-netd.service frr.service
Wants=network-online.target frr.service
ConditionPathExists=/etc/machine-id

[Service]
Type=simple
User=root
Group=root

StateDirectory=railapp/ospf
RuntimeDirectory=railapp
RuntimeDirectoryPreserve=yes
ConfigurationDirectory=railapp

Environment="DATADIR=/var/lib/railapp/ospf"
Environment="WORKSPACE=railapp"
Environment="AGENT_NAME=railapp-ospf"
EnvironmentFile=-/etc/default/railapp-ospf

ExecStart=/usr/local/bin/railapp-ospf
ExecReload=/bin/kill -HUP $MAINPID

Restart=always
RestartSec=2s
RestartPreventExitStatus=100 102 103 104 105 106 107 108 109 111 112 113 114
TimeoutStopSec=15s

StandardOutput=journal
StandardError=journal
SyslogIdentifier=railapp-ospf

[Install]
WantedBy=multi-user.target
```
