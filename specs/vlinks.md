# vlinks — Manifesto de links virtuais do servidor

> Especificação do diretório de configuração, do formato `.ini`, das propriedades, das regras de carregamento e da representação JSON.
> Versão do documento: **0.3** · Data: 2026-11-28
>
> Este documento não trata da implementação do leitor nem do provisionamento de enlaces sobre os links.

As palavras **DEVE**, **NÃO DEVE**, **PODE** e **RECOMENDA-SE** têm o sentido
normativo usual: DEVE é obrigatório, PODE é opcional, RECOMENDA-SE é o
caminho preferido salvo motivo contrário.

---

## 1. Objetivo

O manifesto de `vlinks` declara os **links virtuais de rede** disponíveis em
um servidor — conexões com a Internet ou com redes locais/privadas, em IPv4
ou IPv6 — que servem de **âncora** para a comunicação e o estabelecimento de
conexões e túneis com outros servidores.

- Cada `vlink` descreve **uma única combinação de interface/caminho e família
  IP** (IPv4 ou IPv6). Um servidor com conectividade *dual-stack* na mesma
  interface declara dois `vlinks` distintos (um IPv4 e um IPv6).
- Os arquivos em `/etc/railapp/vlinks/*.ini` constituem a fonte local da
  verdade sobre os links do servidor.
- O carregamento do diretório produz um único objeto JSON indexado pelo nome
  de cada `vlink`, com todas as propriedades preenchidas (valores declarados
  ou valores padrão).

### 1.1 Fora do escopo

Este padrão **não** descreve e **não** define:

- **Identificação do servidor.** O identificador único do servidor possui
  especificação própria e não faz parte da declaração nem do JSON de `vlinks`.
- **Provisionamento e parâmetros internos de túneis.** Chaves criptográficas,
  identificadores de rede virtual (VNI/KEY), endereçamento interno de *overlay*,
  nomes de interfaces virtuais e ciclo de vida dos túneis pertencem a
  especificação separada; este manifesto apenas declara quais protocolos de
  túnel/transporte (`protocols`) e quais faixas de portas TCP/UDP cada `vlink`
  permite transitar.
- **Configuração do sistema operacional.** Declarar um `vlink` não configura
  interfaces, endereços IP, rotas ou regras de firewall no kernel; o manifesto
  retrata os recursos de rede disponíveis no servidor para uso pelos demais
  subsistemas.
- **Roteamento dinâmico e medição ativa de latência ou perda.**

---

## 2. Conceitos

| Termo | Definição |
|---|---|
| **`vlink`** | Declaração lógica de um caminho IP (IPv4 ou IPv6) disponível no servidor para enviar e/ou receber tráfego entre servidores. |
| **Nome do `vlink`** | Identificador único do link dentro do servidor, derivado exclusivamente do nome do arquivo `.ini`. |
| **UUID do `vlink`** | Identificador global único (UUIDv7) gerado na criação do arquivo do `vlink` e preservado durante toda a sua existência. |
| **Família IP** | Versão do protocolo IP do `vlink` (`IPv4` ou `IPv6`), determinada pelo sufixo `4` ou `6` da propriedade `type`. |
| **Domínio de rede (`network`)** | Identificador do meio de conectividade compartilhado. Dois `vlinks` só se alcançam diretamente se pertencerem ao mesmo `network`. |
| **Grupo físico (`group`)** | Identificador local que agrupa `vlinks` dependentes do mesmo circuito físico ou provedor (domínio de falha compartilhado). |
| **Endereço local (`local`)** | Endereço IP com prefixo CIDR configurado na interface de saída do servidor. |
| **Endereço de origem (`bind`)** | Endereço IP local (sem máscara) existente no kernel do servidor onde sockets e conexões ancoradas neste `vlink` fazem *bind*. |
| **Endereço externo (`endpoint`)** | Endereço IP (sem máscara) pelo qual outros servidores no mesmo `network` alcançam este `vlink` de fora para dentro. |
| **Protocolos permitidos (`protocols`)** | Conjunto de protocolos de transporte e tipos de túneis autorizados e tecnicamente viáveis para transitar pelo `vlink`. |

---

## 3. Diretório e arquivos

1. Os arquivos de declaração **DEVEM** residir no diretório
   `/etc/railapp/vlinks/`.
2. Se o diretório `/etc/railapp/vlinks/` não existir ou estiver vazio, o
   carregamento **DEVE** retornar um objeto JSON vazio (`{}`), sem erro.
3. Cada `vlink` **DEVE** ser declarado em arquivo próprio com extensão `.ini`:
   `/etc/railapp/vlinks/<name>.ini`.
4. O carregador **DEVE** inspecionar apenas arquivos regulares (ou *symlinks*
   que apontem para arquivos regulares) cujo nome termine exatamente em `.ini`
   (sensível a maiúsculas) e **não** comece com `.`. Subdiretórios e demais
   arquivos (ex.: `.bak`, `.disabled`, `.swp`, `.exemplo.ini`) **DEVEM** ser
   ignorados silenciosamente.
5. O **nome do `vlink`** (`name`) é obtido removendo-se o sufixo `.ini` do
   nome do arquivo (ex.: `eth0.ini` → `eth0`; `ens192-v6.ini` → `ens192-v6`).
6. O nome do `vlink` **DEVE** obedecer à expressão regular:
   ```
   ^[a-z][a-z0-9-]{0,62}$
   ```
   Isto é: de 1 a 63 caracteres ASCII, iniciando obrigatoriamente por letra
   minúscula (`a-z`), seguido apenas de letras minúsculas (`a-z`), dígitos
   (`0-9`) e hífen (`-`).
7. Um arquivo `.ini` cujo nome base viole a regra acima (por exemplo,
   `Link_1.ini` ou `1eth.ini`) **DEVE** ser ignorado pelo carregador e gerar
   notificação no log.
8. **RECOMENDA-SE** nomear o arquivo a partir da interface onde o `vlink` está
   ancorado, acrescentando sufixo quando houver múltiplos links na mesma
   interface (ex.: `eth0.ini`, `eth0-v4.ini`, `eth0-v6.ini`, `ens192.ini`,
   `vlan10.ini`, `lo1.ini`).
9. Para determinismo, os arquivos válidos **DEVEM** ser processados em ordem
   lexicográfica crescente de `name` (bytes ASCII).

---

## 4. Formato do arquivo `.ini`

Cada arquivo `.ini` descreve **um único `vlink`** em formato plano
(*sectionless*), codificado em UTF-8:

```ini
# Link principal IPv4 - Fibra Operadora A
uuid=019e9ace-a992-79d2-9460-e33944a68428
status=on
type=wan4
group=isp-a
provider=vivo
description=Link dedicado principal SP
interface=ens192
mtu=1500
bw_up=500
bw_down=500
local=198.18.7.2/30
gateway=198.18.7.1
protocols=all
```

Regras sintáticas:

1. **Sem cabeçalhos de seção:** o arquivo **NÃO DEVE** conter seções `[...]`.
   Caso uma linha iniciada por `[` seja encontrada, ela **DEVE** ser ignorada e
   notificada no log, prosseguindo-se a leitura das demais linhas.
2. **Quebras de linha:** `\n` (LF) e `\r\n` (CRLF) **DEVEM** ser aceitos.
3. **Linhas em branco e comentários:** linhas vazias, compostas apenas por
   espaços/tabulações, ou cujo primeiro caractere não-branco seja `#` ou `;`,
   **DEVEM** ser ignoradas. Comentários *inline* ao final de `variavel=valor`
   **não** existem: tudo após o primeiro `=` (descontados espaços nas bordas)
   compõe o valor bruto.
4. **Declaração de propriedade:** cada linha útil tem o formato
   `variavel=valor`, dividida no **primeiro** caractere `=`:
   - Espaços e tabulações ao redor de `variavel` e de `valor` **DEVEM** ser
     removidos (*trim*).
   - Se `valor` estiver envolvido por um par correspondente de aspas duplas
     (`"..."`) ou simples (`'...'`), o par externo de aspas **DEVE** ser
     removido.
   - Linhas sem `=` **DEVEM** ser ignoradas e notificadas no log.
   - Caracteres de controle (`U+0000`–`U+001F` e `U+007F`) em `valor` tornam a
     linha inválida.
5. **Nomes de variáveis:** sempre em minúsculas (`^[a-z][a-z0-9_]*$`).
   Variáveis desconhecidas (bem como `name=...`, já que `name` vem do nome do
   arquivo) **DEVEM** ser ignoradas e notificadas no log.
6. **Chaves repetidas:** se a mesma variável aparecer mais de uma vez no mesmo
   arquivo, o carregador **DEVE** notificar a duplicidade no log e considerar
   a última ocorrência válida (ou o valor padrão, se todas forem inválidas).

---

## 5. Propriedades do `vlink`

Todo objeto `vlink` possui **exatamente 23 propriedades**. Todas são opcionais
no arquivo `.ini` (assumindo seu valor padrão quando omitidas ou inválidas) e
**todas DEVEM estar presentes** no objeto JSON resultante.

### 5.1 Resumo das propriedades

| Propriedade | Tipo JSON | Padrão | Resumo |
|---|---|---|---|
| `name` | `string` | *(nome do arquivo)* | Nome único do `vlink` no servidor (somente leitura a partir do `.ini`). |
| `uuid` | `string` | *(UUIDv7 gerado)* | Identificador global único UUIDv7 do `vlink`. |
| `status` | `string` | `"on"` | Estado administrativo: `"on"` (ativo) ou `"off"` (inativo). |
| `type` | `string` | `"wan4"` *(ou `"wan6"`)* | Topologia e família IP do `vlink` (seção 5.3). |
| `network` | `string` | `"internet"` ou `"lan"` | Domínio de rede compartilhado (seção 5.4). |
| `direction` | `string` | `"both"` ou `"outbound"` | Direção permitida para conexões: `"both"`, `"outbound"` ou `"inbound"`. |
| `trusted` | `boolean` | `false` | Indica se o meio físico/rede subjacente já é privado e confiável. |
| `group` | `string` | `"default"` | Grupo local de circuito físico / risco compartilhado. |
| `provider` | `string` | `""` | Identificador curto do provedor, operadora ou nuvem. |
| `description` | `string` | `""` | Descrição livre em linha única. |
| `interface` | `string` | `""` | Interface de rede de saída no sistema operacional. |
| `mtu` | `number` (int) | `1500` | MTU da interface de saída em bytes. |
| `bw_up` | `number` (int) | `0` | Limite nominal de upload em Mbps (`0` = ilimitado). |
| `bw_down` | `number` (int) | `0` | Limite nominal de download em Mbps (`0` = ilimitado). |
| `local` | `string` | `""` | Endereço IP com máscara CIDR na interface de saída. |
| `gateway` | `string` | `""` | Endereço IP do gateway do link (sem máscara). |
| `bind` | `string` | *(IP de `local` ou `""`)* | Endereço IP local (sem máscara) para *bind* de sockets. |
| `endpoint` | `string` | *(`bind` ou `""`)* | Endereço IP externo (sem máscara) anunciado aos demais servidores. |
| `protocols` | `string` | `"all"` | Lista CSV normalizada de protocolos de transporte/túnel permitidos (seção 5.7). |
| `udp_sports` | `string` | `""` | Expressão de portas UDP locais de origem permitidas (seção 5.8). |
| `udp_dports` | `string` | `""` | Expressão de portas UDP locais de destino/entrada permitidas (seção 5.8). |
| `tcp_sports` | `string` | `""` | Expressão de portas TCP locais de origem permitidas (seção 5.8). |
| `tcp_dports` | `string` | `""` | Expressão de portas TCP locais de destino/entrada permitidas (seção 5.8). |

> Nenhum campo assume `null` no JSON: textos não aplicáveis ou não informados
> usam `""` (string vazia) e inteiros sem limite usam `0`.

---

### 5.2 Identificação, estado e metadados

#### `name`
- **Origem:** nome do arquivo sem `.ini`. Não é lido de dentro do arquivo.
- **Formato:** `^[a-z][a-z0-9-]{0,62}$`.

#### `uuid`
- **Formato:** UUIDv7 canônico de 36 caracteres em hexadecimal minúsculo
  (`xxxxxxxx-xxxx-7xxx-xxxx-xxxxxxxxxxxx`, variante RFC 9562).
- **Geração:** ferramentas de criação e carregadores que originam `uuid`
  **DEVEM** gerar UUIDv7 em **nível 3** (nanossegundos) com a biblioteca
  [`github.com/patrickbrandao/go-loghub-uuidv7`](https://github.com/patrickbrandao/go-loghub-uuidv7)
  (`uuidv7.Generate(uuidv7.Level3)`), ou implementação equivalente da mesma
  especificação. Na leitura, qualquer UUIDv7 sintaticamente válido **DEVE** ser
  aceito (normalizado para minúsculas).
- **Ausência ou valor inválido:** se `uuid` estiver omitido ou inválido no
  arquivo `.ini`, o carregador **DEVE** gerar imediatamente um novo UUIDv7
  nível 3 em minúsculas, emitir notificação no log e, caso possua permissão de
  escrita, **atualizar/persistir** `uuid=<novo-uuid>` no próprio arquivo `.ini`
  (preservando as demais linhas e comentários) para manter o mesmo `uuid` em
  carregamentos futuros.

#### `status`
- **Valores válidos (`.ini` e JSON):** `"on"` ou `"off"` (comparação
  *case-insensitive* na leitura do `.ini`, normalizado para minúsculas no
  JSON).
- **Padrão:** `"on"`.
- **Semântica:** `"off"` mantém o `vlink` inventariado no objeto JSON, porém
  administrativamente desativado para uso operacional.

#### `group`
- **Formato:** `^[a-z0-9][a-z0-9_-]{0,62}$`.
- **Padrão:** `"default"`.
- **Semântica:** identifica o circuito físico ou serviço de acesso ao qual o
  `vlink` pertence no servidor. Dois `vlinks` no mesmo servidor com o mesmo
  `group` (por exemplo, `eth0-v4` e `eth0-v6` na mesma fibra) compartilham
  destino físico: uma queda do circuito afeta ambos e o tráfego de ambos
  disputa o mesmo meio. Links de operadoras independentes **DEVEM** usar
  valores de `group` distintos (ex.: `isp1` e `isp2`).

#### `provider`
- **Formato:** `^[a-z0-9][a-z0-9._-]{0,62}$` ou `""`. Letras maiúsculas no
  `.ini` **PODEM** ser convertidas para minúsculas ou rejeitadas; **RECOMENDA-SE**
  normalizar para minúsculas quando os demais caracteres forem válidos.
- **Padrão:** `""`.
- **Exemplos:** `"vivo"`, `"claro"`, `"aws"`, `"oracle-sa-saopaulo-1"`, `"ix-sp"`.

#### `description`
- **Formato:** texto UTF-8 livre, sem caracteres de controle, de 0 a 255 bytes.
- **Padrão:** `""`.

---

### 5.3 Topologia e família IP (`type`)

A propriedade `type` combina a **topologia de acesso** e a **família IP**
(`4` = IPv4, `6` = IPv6). Existem exatamente **10 valores válidos**:

| Valor (`IPv4` / `IPv6`) | Topologia | Descrição |
|---|---|---|
| `wan4` / `wan6` | Público direto | Conexão com a Internet cujo endereço IP público/global está configurado diretamente na interface de saída (`local`). |
| `loopback4` / `loopback6` | Público em loopback | Conexão com a Internet cujo endereço IP público/global está configurado em interface *loopback* local (`bind`), enquanto a interface física de saída (`local`) usa endereço de trânsito ou privado. |
| `dnat4` / `dnat6` | NAT 1:1 / DMZ / Cloud | Servidor com endereço IP privado na interface local (`local` / `bind`), mas alcançável de fora por um endereço IP público dedicado (`endpoint`) via NAT 1:1, DMZ ou redirecionamento de portas (comum em IaaS/nuvem pública e firewalls de borda). |
| `nat4` / `nat6` | NAT / CGNAT de saída | Conexão com a Internet atrás de NAT44, CGNAT ou NAT66 **sem qualquer possibilidade de receber conexões de entrada**: `direction` é forçadamente `"outbound"` (não é possível `"inbound"` nem `"both"`), `endpoint` é sempre `""` e `*_dports` são sempre `""`. |
| `lan4` / `lan6` | Rede local / privada | Conexão em rede privada ou local (LAN, VLAN, MPLS, interconexão direta ou VPC) usada para alcançar outros servidores no mesmo domínio `network` sem transitar pela Internet pública. |

> **Conectividade *dual-stack* assimétrica (ex.: `nat4` + `wan6`):** como cada
> arquivo `.ini` declara uma única família IP, um servidor conectado a um
> provedor que entrega IPv4 privado/CGNAT e IPv6 público global na mesma
> interface declara dois `vlinks` independentes compartilhando os mesmos
> valores de `interface` e `group`: um com `type=nat4` (forçadamente
> `direction="outbound"`, `endpoint=""` e restrito a protocolos L4 com portas)
> e outro com `type=wan6` (`direction="both"` e `endpoint` global).

**Padrão quando `type` é omitido ou inválido:**
- Se o valor bruto de `local` no arquivo `.ini` for um prefixo CIDR IPv6
  sintaticamente válido, `type` assume `"wan6"`;
- Caso contrário, `type` assume `"wan4"`.

A família IP definida por `type` governa a validação de `local`, `gateway`,
`bind`, `endpoint`, `mtu` e `protocols`.

---

### 5.4 Domínio de rede, direção e confiança (`network`, `direction`, `trusted`)

#### `network`
- **Formato:** `^[a-z0-9][a-z0-9._-]{0,62}$`.
- **Padrão:**
  - `"lan"` quando `type` for `lan4` ou `lan6`;
  - `"internet"` para todos os demais tipos (`wan4`, `wan6`, `loopback4`,
    `loopback6`, `dnat4`, `dnat6`, `nat4`, `nat6`).
- **Semântica:** define o domínio de alcançabilidade mútua. Dois `vlinks` em
  servidores distintos somente podem formar enlace entre si se possuírem
  **exatamente o mesmo valor de `network`** (por exemplo, ambos `"internet"`,
  ou ambos `"dc-sp-vlan10"`). Em ambientes com múltiplas redes locais isoladas
  (ex.: `10.0.0.0/24` em datacenters distintos), cada segmento privado **DEVE**
  receber um nome de `network` próprio para evitar pareamentos falsos.

#### `direction`
- **Valores válidos:**
  - `"both"`: pode iniciar conexões de saída e aceitar conexões de entrada;
  - `"outbound"`: pode apenas iniciar conexões de saída (não recebe conexões
    iniciadas por outros servidores);
  - `"inbound"`: pode apenas aceitar conexões de entrada (modo passivo).
- **Imposição obrigatória para `nat4` e `nat6`:** servidores atrás de NAT/CGNAT
  sem possibilidade de receber conexões de entrada (`type` igual a `nat4` ou
  `nat6`) têm `direction` **forçadamente igual a `"outbound"`** — **não é
  possível** usar `"inbound"` nem `"both"`. Caso o arquivo `.ini` declare
  `"inbound"`, `"both"` ou qualquer outro valor em um `vlink` `nat4`/`nat6`, o
  carregador **DEVE** ignorar o valor informado, notificar no log e impor
  `"outbound"`.
- **Padrão:**
  - `"outbound"` quando `type` for `nat4` ou `nat6`;
  - `"both"` para todos os demais tipos.

#### `trusted`
- **Valores aceitos no `.ini`:** `true`, `false`, `on`, `off`, `1`, `0`
  (*case-insensitive*).
- **Representação no JSON:** booleano nativo (`true` ou `false`).
- **Padrão:** `false` para **todos** os tipos (inclusive `lan4` e `lan6`).
- **Semântica:** quando `true`, declara explicitamente que o enlace subjacente
  (ex.: cabo cruzado dedicado ou VLAN isolada fisicamente) já é considerado
  privado e seguro pelo administrador, informação que camadas superiores podem
  consultar ao decidir políticas de encapsulamento ou criptografia.

---

### 5.5 Interface, MTU e largura de banda (`interface`, `mtu`, `bw_up`, `bw_down`)

#### `interface`
- **Formato:** nome de interface de rede do sistema operacional
  (`^[A-Za-z0-9._:-]{1,15}$`) ou `""`.
- **Padrão:** `""`.
- **Semântica:** interface de saída do tráfego (ex.: `"eth0"`, `"ens192"`,
  `"eno1"`, `"vlan20"`, `"pppoe0"`). Em links `loopback4`/`loopback6`,
  `interface` indica a interface física/VLAN por onde os pacotes deixam o
  servidor rumo ao `gateway`, e não a interface *loopback* (o kernel localiza
  automaticamente o IP de `bind` configurado em `lo`/`lo1`).

#### `mtu`
- **Formato:** inteiro decimal em bytes.
- **Faixa válida:**
  - Para tipos IPv4 (`*4`): de `576` a `9216` (inclusive);
  - Para tipos IPv6 (`*6`): de `1280` a `9216` (inclusive, conforme RFC 8200).
- **Padrão:** `1500`.

#### `bw_up` e `bw_down`
- **Formato:** inteiro decimal `>= 0` (até `10000000`), expresso em
  **megabits por segundo (Mbps)**.
- **Padrão:** `0`.
- **Semântica:** `bw_up` informa a capacidade nominal de transmissão
  (*upload*) do servidor para a rede nesse `vlink`; `bw_down` informa a
  capacidade nominal de recepção (*download*) da rede para o servidor. O valor
  `0` significa capacidade ilimitada ou não especificada.

---

### 5.6 Endereçamento IP (`local`, `gateway`, `bind`, `endpoint`)

Todos os endereços IP **DEVEM** ser endereços IP literais sintaticamente
válidos da mesma família indicada por `type` (IPv4 para `*4`; IPv6 para `*6`).
Nomes DNS (FQDN) **NÃO DEVEM** ser aceitos em nenhum campo de endereço. No
JSON, endereços IPv4 são formatados em notação decimal pontuada canônica e
endereços IPv6 na representação textual canônica em minúsculas da **RFC 5952**
(ex.: `2001:db8:128::2`).

#### `local`
- **Formato:** notação CIDR obrigatória `<ip>/<prefixo>`, preservando os bits
  de host do endereço da interface (ex.: `"198.18.7.2/30"`,
  `"192.168.14.2/24"`, `"2001:db8:128::2/64"`).
  - Para IPv4 (`*4`): prefixo inteiro de `1` a `32`.
  - Para IPv6 (`*6`): prefixo inteiro de `1` a `128`.
  - Um IP sem `/prefixo` é inválido para `local`.
- **Padrão:** `""`.

#### `gateway`
- **Formato:** endereço IP puro **sem** máscara/prefixo (ex.: `"198.18.7.1"`,
  `"fe80::1"` ou `"2001:db8:128::1"`), ou `""`.
- **Padrão:** `""` (válido em enlaces `lan4`/`lan6` em camada 2 direta ou
  interfaces ponto-a-ponto sem gateway).

#### `bind`
- **Formato:** endereço IP puro **sem** máscara/prefixo, correspondente ao IP
  local no servidor onde conexões ancoradas neste `vlink` fazem *bind*.
- **Padrão quando omitido ou inválido:**
  - Quando `type` for `loopback4` ou `loopback6`: `""` (pois o endereço de
    *loopback* difere de `local` e precisa ser informado explicitamente);
  - Para todos os demais tipos (`wan4/6`, `dnat4/6`, `nat4/6`, `lan4/6`):
    assume a parte `<ip>` extraída de `local` (ou `""` se `local` for `""`).

#### `endpoint`
- **Formato:** endereço IP puro **sem** máscara/prefixo pelo qual servidores
  remotos alcançam este `vlink`, ou `""`.
- **Restrições e padrão quando omitido ou inválido:**
  - Quando `type` for `nat4` ou `nat6`: **DEVE** ser sempre `""` (se um valor
    não vazio for informado no `.ini`, o carregador **DEVE** ignorá-lo,
    notificar no log e usar `""`);
  - Quando `direction` for `"outbound"`: se omitido assume `""` (e, mesmo que
    preenchido, pares remotos **NÃO DEVEM** iniciar conexões contra um `vlink`
    cujo `direction` seja `"outbound"`);
  - Quando `type` for `dnat4` ou `dnat6`: se omitido ou inválido assume `""`
    (jamais herda `bind`, pois `bind` em `dnat` é um IP privado local não
    roteável externamente);
  - Quando `type` for `wan4`, `wan6`, `loopback4`, `loopback6`, `lan4` ou
    `lan6` (e `direction` não for `"outbound"`): se omitido ou inválido assume
    o valor efetivo de `bind`.

Resumo do relacionamento padrão entre `local`, `bind` e `endpoint`:

| `type` | `local` (exemplo) | `bind` efetivo (se omitido) | `endpoint` efetivo (se omitido) |
|---|---|---|---|
| `wan4` | `"198.18.1.3/30"` | `"198.18.1.3"` | `"198.18.1.3"` |
| `loopback4` | `"192.168.14.2/24"` | *(exige declarar ex.: `"198.18.8.17"`, senão `""`)* | igual a `bind` (`"198.18.8.17"`) |
| `dnat4` | `"10.0.1.10/24"` | `"10.0.1.10"` | *(exige declarar IP público ex.: `"203.0.113.20"`, senão `""`)* |
| `nat4` | `"192.168.1.50/24"` | `"192.168.1.50"` | `""` *(sempre vazio)* |
| `lan4` | `"10.10.0.2/24"` | `"10.10.0.2"` | `"10.10.0.2"` |

---

### 5.7 Protocolos de transporte e túneis permitidos (`protocols`)

A propriedade `protocols` informa quais protocolos de camada de transporte e
quais tipos específicos de túneis podem transitar por este `vlink`. Ela permite
tanto autorizar famílias inteiras de transporte (ex.: `udp4` para qualquer VPN
sobre UDP em IPv4) quanto restringir severamente o link a tecnologias pontuais
(ex.: apenas `wireguard4`) ou excluir protocolos bloqueados por inspeção
profunda de pacotes (DPI) ou políticas de nuvem/operadora (ex.:
`all,-wireguard` ou `udp,-wireguard4,-openvpn`).

- **Padrão quando omitido ou vazio no `.ini`:** `"all"`.
- **Quando todos os itens declarados no `.ini` forem inválidos/incompatíveis ou
  tudo for excluído:** `"none"` (com notificação no log).

#### 5.7.1 Catálogo de palavras-chave

As palavras-chave dividem-se em **valores especiais**, **grupos de transporte
(guarda-chuvas)**, **atalhos multi-transporte** e **protocolos elementares**.
Formas neutras (sem sufixo `4`/`6`) no `.ini` são resolvidas automaticamente
para a família IP do `type` do `vlink`; formas explícitas da família oposta
(ex.: `gre6` em um link `wan4`) são inválidas naquele `vlink`.

| Categoria | Atalho neutro (`.ini`) | Variante IPv4 (`*4`) | Variante IPv6 (`*6`) | Viável em `nat4`/`nat6`? | Viável em `wan*`/`loopback*`/`dnat*`? | Viável em `lan4`/`lan6`? | Portas aplicáveis |
|---|---|---|---|---|---|---|---|
| **Especiais** | `all`, `none` | — | — | Sim *(filtra pelo `type`)* | Sim *(filtra pelo `type`)* | Sim *(filtra pelo `type`)* | conforme protocolo |
| **Grupo UDP** | `udp` | `udp4` | `udp6` | Sim | Sim | Sim | `udp_sports` / `udp_dports` |
| **Grupo TCP** | `tcp` | `tcp4` | `tcp6` | Sim | Sim | Sim | `tcp_sports` / `tcp_dports` |
| **Transporte SCTP** | `sctp` | `sctp4` | `sctp6` | Sim | Sim | Sim | — |
| **Sobre UDP (com sessão/roaming)** | `wireguard`, `openvpn-udp`, `ipsec-natt`, `l2tp` | `wireguard4`, `openvpn-udp4`, `ipsec-natt4`, `l2tp4` | `wireguard6`, `openvpn-udp6`, `ipsec-natt6`, `l2tp6` | Sim | Sim | Sim | `udp_sports` / `udp_dports` |
| **Sobre UDP (unicast sem roaming)** | `vxlan`, `geneve`, `fou`, `gue`, `bareudp` | `vxlan4`, `geneve4`, `fou4`, `gue4`, `bareudp4` | `vxlan6`, `geneve6`, `fou6`, `gue6`, `bareudp6` | **Não** | Sim | Sim | `udp_sports` / `udp_dports` |
| **Sobre UDP (multicast)** | `vxlan-mcast` | `vxlan-mcast4` | `vxlan-mcast6` | **Não** | **Não** | Sim | `udp_sports` / `udp_dports` |
| **Sobre TCP** | `openvpn-tcp` | `openvpn-tcp4` | `openvpn-tcp6` | Sim | Sim | Sim | `tcp_sports` / `tcp_dports` |
| **Atalho OpenVPN** | `openvpn` | `openvpn4` *(= `openvpn-udp4` + `openvpn-tcp4`)* | `openvpn6` *(= `openvpn-udp6` + `openvpn-tcp6`)* | Sim | Sim | Sim | `udp_*` e `tcp_*` |
| **Atalho IPsec** | `ipsec` | `ipsec4` *(= `esp4` + `ipsec-natt4`)* | `ipsec6` *(= `esp6` + `ipsec-natt6`)* | Parcial *(apenas `ipsec-natt*`)* | Sim | Sim | `udp_*` em `ipsec-natt*` |
| **Direto sobre IP (IP-in-IP / 6in4)** | `ipip`, `sit` | `ipip4` *(IP Proto 4)*, `sit4` *(6in4, IP Proto 41; aceita `sit`)* | `ip6tnl` *(IPv6 DestOpt/4/41; aceita `ipip` ou `ipip6`)* | **Não** | Sim | Sim | Não usa portas |
| **Direto sobre IP (GRE e derivados)** | `gre`, `gretap`, `erspan`, `eoip` | `gre4`, `gretap4`, `erspan4`, `eoip4` | `gre6`, `gretap6`, `erspan6`, `eoip6` | **Não** | Sim | Sim | Não usa portas |
| **Direto sobre IP (ESP)** | `esp` | `esp4` *(IP Proto 50 — XFRM/VTI)* | `esp6` *(IP Proto 50 — XFRM/VTI6)* | **Não** | Sim | Sim | Não usa portas |
| **Camada 2 pura** | `macsec` | `macsec` *(IEEE 802.1AE)* | `macsec` *(IEEE 802.1AE)* | **Não** | **Não** | Sim *(somente se `gateway == ""`)* | Não usa portas |

Relação hierárquica entre grupos e protocolos específicos (onde `F` é `4` ou `6`):

- **`udpF` cobre:** todos os túneis sobre UDP viáveis para o `type` do `vlink`:
  - em `natF`: apenas os protocolos com sessão/roaming (`ipsec-nattF`, `l2tpF`,
    `openvpn-udpF`, `wireguardF`);
  - em `wanF`, `loopbackF` e `dnatF`: os acima acrescidos de `bareudpF`, `fouF`,
    `geneveF`, `gueF` e `vxlanF`;
  - em `lanF`: todos os acima acrescidos de `vxlan-mcastF`.
  Declarar `udp4` libera todos os tipos UDP viáveis daquele `vlink`; declarar
  `wireguard4` libera unicamente WireGuard sobre IPv4.
- **`tcpF` cobre:** `openvpn-tcpF` e qualquer encapsulamento genérico sobre TCP.
  Declarar `openvpn-tcp4` libera unicamente OpenVPN sobre TCP/IPv4.
- **`all` cobre:** todos os grupos e protocolos viáveis para a família IP e
  topologia (`type` e `gateway`) daquele `vlink`:
  - Em `nat4` / `nat6`: `udpF`, `tcpF` e `sctpF` (protocolos diretos sobre IP,
    multicast e `macsec` **não atravessam NAT/CGNAT** e são sempre rejeitados
    nesses tipos);
  - Em `wanF`, `loopbackF` e `dnatF`: `udpF` (unicast), `tcpF`, `sctpF` e todos
    os protocolos diretos sobre IP da família `F` (`ipip4`/`sit4` no IPv4;
    `ip6tnl` no IPv6; `greF`, `gretapF`, `erspanF`, `eoipF`, `espF`);
  - Em `lanF`: todos os de `wanF` acrescidos de `vxlan-mcastF`, e também
    `macsec` quando `gateway == ""` (enlace Ethernet L2 direto sem salto L3).

#### 5.7.2 Sintaxe de expressão, exclusão (`-`) e normalização para JSON

No arquivo `.ini`, `protocols` consiste em itens separados por vírgula (`,`),
avaliados da esquerda para a direita (*case-insensitive*, espaços ao redor das
vírgulas ignorados):

1. **Inclusão (`<item>`):** adiciona o protocolo ou grupo (restrito aos itens
   viáveis para o `type` do `vlink`). Se `<item>` for desconhecido ou
   incompatível com o `type`/família do `vlink` (ex.: `gre4` em `nat4`, `gre6`
   em `wan4`, `macsec` em `wan4`), o item **DEVE** ser ignorado com notificação
   no log.
2. **Exclusão (`-<item>`):** remove do conjunto acumulado o protocolo ou grupo
   indicado (ex.: `all,-wireguard` ou `udp,-wireguard4,-openvpn`). Se `none`
   aparecer como inclusão (`protocols=none`), esvazia o conjunto acumulado.
3. **Normalização canônica para o JSON:**
   - Se o conjunto resultante estiver vazio: `"none"`.
   - Se o conjunto resultante cobrir integralmente todos os protocolos e grupos
     viáveis daquele `vlink` sem nenhuma exclusão efetiva: `"all"`.
   - Se `udpF` (via `udp`, `udpF` ou `all`) estiver ativo e **nenhum** membro
     UDP viável tiver sido excluído por `-...`, todos os seus membros são
     representados de forma compacta pelo único token `"udpF"`; caso pelo menos
     um membro UDP tenha sido excluído (ex.: `udp,-wireguard`), `"udpF"` é
     expandido nos membros UDP viáveis restantes.
   - A mesma regra aplica-se a `tcpF`: permanece `"tcpF"` se incluído como
     grupo sem exclusão de `openvpn-tcpF`; se o usuário incluiu apenas
     `openvpn-tcp`, serializa-se `"openvpn-tcpF"` (sem promover a `"tcpF"`).
   - Atalhos multi-transporte (`openvpn`, `ipsec`) são sempre expandidos em
     seus componentes viáveis (ex.: `ipsec` em `wan4` → `"esp4,ipsec-natt4"`;
     `ipsec` em `nat4` → `"ipsec-natt4"`, notificando no log que `esp4` não é
     suportado em `nat4`).
   - Os tokens resultantes são ordenados em ordem lexicográfica ASCII, sem
     duplicatas, unidos por `,` sem espaços.

Exemplos de normalização de `protocols`:

| `type` do `vlink` | Valor declarado no `.ini` | Valor normalizado no JSON |
|---|---|---|
| qualquer | *(omitido)* ou `all` | `"all"` |
| `wan4` | `udp` | `"udp4"` |
| `wan6` | `udp,gre` | `"gre6,udp6"` |
| `wan4` | `wireguard` | `"wireguard4"` |
| `wan4` | `udp,-wireguard,-openvpn` | `"bareudp4,fou4,geneve4,gue4,ipsec-natt4,l2tp4,vxlan4"` |
| `wan4` | `all,-wireguard` | `"bareudp4,eoip4,erspan4,esp4,fou4,geneve4,gre4,gretap4,gue4,ipip4,ipsec-natt4,l2tp4,openvpn-udp4,sctp4,sit4,tcp4,vxlan4"` |
| `nat4` | `udp,gre4` | `"udp4"` *(notifica no log que `gre4` não passa em `nat4`)* |
| `nat4` | `gre4` | `"none"` *(notifica no log; nenhum protocolo viável restou)* |
| `lan4` *(com `gateway=""`)* | `macsec,vxlan-mcast` | `"macsec,vxlan-mcast4"` |

---

### 5.8 Expressões de portas TCP e UDP (`udp_sports`, `udp_dports`, `tcp_sports`, `tcp_dports`)

As quatro propriedades de portas restringem as portas de camada 4 utilizáveis
por protocolos sobre **UDP** e **TCP** ancorados no `vlink`:

- `udp_sports`: portas UDP locais que **PODEM** ser usadas como porta de origem
  ao iniciar conexões UDP a partir deste `vlink`;
- `udp_dports`: portas UDP locais nas quais este `vlink` **PODE** escutar e ser
  atingido por conexões UDP vindas de outros servidores;
- `tcp_sports`: portas TCP locais que **PODEM** ser usadas como porta de origem
  ao iniciar conexões TCP a partir deste `vlink`;
- `tcp_dports`: portas TCP locais nas quais este `vlink` **PODE** escutar e ser
  atingido por conexões TCP vindas de outros servidores.

> Protocolos sem portas na camada 4 (`ipip4`, `sit4`, `ip6tnl`, `gre4/6`,
> `gretap4/6`, `erspan4/6`, `eoip4/6`, `esp4/6` e `macsec`) e `sctp4/6`
> ignoram `udp_*` e `tcp_*`.

**Restrição para links sem entrada (`nat4`, `nat6` ou `direction == "outbound"`):**
- Quando `type` for `nat4`/`nat6` ou `direction` for `"outbound"`, o `vlink`
  não aceita conexões entrantes; portanto, `udp_dports` e `tcp_dports` **DEVEM**
  ser forçadamente iguais a `""` (notificando no log caso algum valor não vazio
  tenha sido informado no `.ini`).

**Sintaxe da expressão de portas:**
- String vazia `""` significa **sem restrição declarada pelo `vlink`** para
  aquele sentido/protocolo (o subsistema consumidor aplica sua própria faixa
  padrão de portas).
- Quando não vazia, consiste em um ou mais itens separados por vírgula (`,`),
  onde cada item é:
  - uma porta individual `<P>` (`1 <= P <= 65535`); ou
  - um intervalo inclusivo `<inicio>-<fim>` (`1 <= inicio <= fim <= 65535`).
- Espaços ao redor de `,` e `-` no `.ini` **DEVEM** ser aceitos e removidos na
  normalização para o JSON, bem como zeros à esquerda em números de porta.
- Exemplo válido normalizado: `"51000-51090,52000,53002-53004"`.
- Se qualquer item da expressão for malformado, contiver porta `0`, porta
  `> 65535` ou intervalo invertido (`inicio > fim`), toda a expressão daquela
  propriedade **DEVE** ser considerada inválida, gerando notificação no log e
  assumindo o padrão `""`.

---

## 6. Regras de carregamento e ordem de resolução

Ao carregar um arquivo `/etc/railapp/vlinks/<name>.ini`, o software **DEVE**
ser tolerante a falhas por propriedade: **nenhum erro de sintaxe em linha,
variável desconhecida ou valor inválido descarta um arquivo cujo `<name>.ini`
seja válido**. Toda ocorrência inválida **DEVE** ser registrada no log
informando o arquivo, a linha/variável e o motivo, aplicando-se o valor padrão
correspondente.

Para evitar dependências circulares entre propriedades cujos padrões e
restrições dependem de outras, o carregador **DEVE** resolver os valores
exatamente nesta ordem:

1. **`name`**: extraído do nome do arquivo.
2. **`type`**: validado contra os 10 valores da seção 5.3; se ausente ou
   inválido, infere `"wan6"` caso o valor bruto de `local` seja um CIDR IPv6
   válido, ou `"wan4"` caso contrário. Fixa-se então a família IP (`4` ou `6`).
3. **`uuid`**: validado como UUIDv7; se ausente ou inválido, gera novo UUIDv7
   nível 3 em minúsculas, notifica no log e tenta persistir no arquivo `.ini`.
4. **Campos independentes**: `status`, `group`, `provider`, `description`,
   `interface`, `trusted`, `bw_up`, `bw_down`, `udp_sports`, `tcp_sports` —
   cada um validado isoladamente e substituído por seu padrão se ausente ou
   inválido.
5. **`mtu`**: validado conforme o mínimo da família IP de `type` (`576` para
   `*4`, `1280` para `*6`) e máximo `9216`; padrão `1500`.
6. **`network`**: validado; se ausente ou inválido, assume `"lan"` para
   `lan4`/`lan6` ou `"internet"` para os demais tipos.
7. **`direction`**: validado; se `type` for `nat4`/`nat6`, impõe forçadamente
   `"outbound"` (não sendo possíveis `"inbound"` nem `"both"`, notificando no
   log caso outro valor tenha sido declarado); nos demais tipos, padrão
   `"both"`.
8. **`udp_dports` e `tcp_dports`**: se `type` for `nat4`/`nat6` ou `direction`
   for `"outbound"`, impõe `""` (notificando no log caso houvesse valor no
   `.ini`); nos demais casos, valida a expressão de portas (padrão `""`).
9. **`local` e `gateway`**: validados contra a família IP de `type` (`local`
   com CIDR obrigatório, `gateway` sem máscara), normalizados canonicamente;
   padrão `""`.
10. **`bind`**: validado contra a família IP de `type` (sem máscara); se
    ausente ou inválido, assume `""` em `loopback4`/`loopback6` ou o IP de
    `local` nos demais tipos.
11. **`endpoint`**: se `type` for `nat4`/`nat6`, assume `""` (notificando se
    havia valor declarado); senão, valida contra a família IP de `type` (sem
    máscara) e, se ausente ou inválido, assume `""` quando `direction == "outbound"`
    ou quando `type` for `dnat4`/`dnat6`, ou assume `bind` nos demais casos.
12. **`protocols`**: se omitido ou vazio, assume `"all"`; se informado, avalia
    inclusões e exclusões (`-`) filtradas por `type` e `gateway` conforme a
    seção 5.7, resultando em `"all"`, `"none"` ou na lista CSV canônica
    ordenada.

---

## 7. Estrutura JSON resultante

A coleção carregada de `/etc/railapp/vlinks/` **DEVE** ser representada por um
**objeto JSON** onde:

- cada **chave** é o nome do `vlink` (`name`);
- cada **valor** é o objeto completo contendo **todas as 23 propriedades**
  daquele `vlink`.

Esquema estrutural de um item:

```json
{
  "<name>": {
    "name": "<string>",
    "uuid": "<string:uuidv7>",
    "status": "on",
    "type": "wan4",
    "network": "internet",
    "direction": "both",
    "trusted": false,
    "group": "default",
    "provider": "",
    "description": "",
    "interface": "",
    "mtu": 1500,
    "bw_up": 0,
    "bw_down": 0,
    "local": "",
    "gateway": "",
    "bind": "",
    "endpoint": "",
    "protocols": "all",
    "udp_sports": "",
    "udp_dports": "",
    "tcp_sports": "",
    "tcp_dports": ""
  }
}
```

---

## 8. Elegibilidade operacional e compatibilidade entre `vlinks`

Como arquivos `.ini` incompletos ou desativados continuam presentes no JSON
com valores padrão, os subsistemas consumidores que ancoram conexões nos
`vlinks` **DEVEM** observar os critérios objetivos abaixo.

### 8.1 Elegibilidade individual de um `vlink`

Um `vlink` é considerado **operacionalmente apto** quando satisfaz
simultaneamente:

1. `status == "on"`;
2. `uuid != ""`;
3. `local != ""` e `bind != ""`;
4. Se `direction` for `"both"` ou `"inbound"`, `endpoint != ""`;
5. `protocols != "none"` *(exceção: um `vlink` do tipo `lan4` ou `lan6` com
   `protocols == "none"` permanece elegível exclusivamente para adjacências
   nativas sem encapsulamento `direct4`/`direct6` conforme `./specs/tunnels.md`)*.

Um `vlink` que não cumpra todas as condições acima permanece visível no
inventário JSON, mas **NÃO DEVE** ser utilizado para ancorar conexões ativas.

### 8.2 Compatibilidade de par entre dois servidores

Dados um `vlink` $A$ (no servidor A) e um `vlink` $B$ (no servidor B), o par
$(A, B)$ é **compatível** para estabelecer comunicação direta quando:

1. Ambos $A$ e $B$ são operacionalmente aptos (seção 8.1);
2. Ambos pertencem à **mesma família IP** (ambos terminam em `4` ou ambos
   terminam em `6`);
3. Ambos declaram exatamente o **mesmo `network`** ($A.\text{network} = B.\text{network}$);
4. Existe pelo menos um sentido viável de iniciação:
   - $A$ inicia (`direction` em `{"both", "outbound"}`) **e** $B$ aceita
     (`direction` em `{"both", "inbound"}`, com $B.\text{endpoint} \neq \text{""}$); **ou**
   - $B$ inicia (`direction` em `{"both", "outbound"}`) **e** $A$ aceita
     (`direction` em `{"both", "inbound"}`, com $A.\text{endpoint} \neq \text{""}$);
5. **Interseção de protocolos não vazia:** expandindo-se os conjuntos efetivos
   de `protocols` de $A$ e de $B$ (conforme seção 5.7.1), existe pelo menos um
   protocolo comum permitido em ambos os lados.

Consequências diretas para camadas superiores:

- **Par `nat4` ↔ `nat4`** (ambos `direction: "outbound"`): incompatível para
  conexão direta sem intermediário, pois nenhum dos lados aceita entrada nem
  possui `endpoint`.
- **Par `nat4` ↔ `wan4` / `loopback4` / `dnat4`**: compatível em sentido único
  de iniciação apenas para protocolos L4 comuns (`udp4`, `tcp4`, `sctp4` ou
  seus membros). Para túneis UDP, o iniciador respeita seu `udp_sports` e o
  receptor seu `udp_dports`; para túneis TCP, o iniciador respeita seu
  `tcp_sports` e o receptor seu `tcp_dports`.
- **Protocolos sem estado sobre IP (`gre*`, `gretap*`, `ipip4`, `sit4`,
  `ip6tnl`, `esp*`):** exigem que ambos os lados suportem o protocolo e tenham
  alcançabilidade mútua dos endereços externos, ignorando `udp_*` e `tcp_*`.
- **Teto de MTU do caminho base:** dado por $\min(A.\text{mtu}, B.\text{mtu})$,
  sobre o qual camadas superiores descontam o *overhead* do protocolo escolhido.
- **Confiança mútua do meio:** o enlace subjacente entre $A$ e $B$ só pode ser
  tratado como meio confiável quando $A.\text{trusted} = \text{true}$ **e**
  $B.\text{trusted} = \text{true}$.

---

## 9. Exemplos completos

Considere um servidor que possui cinco arquivos em `/etc/railapp/vlinks/`:

1. `ens192-v4.ini` — Link Internet IPv4 público direto (*dual-stack* com
   `ens192-v6` no mesmo circuito `isp-principal`, todos os protocolos liberados);
2. `ens192-v6.ini` — Link Internet IPv6 global no mesmo circuito físico;
3. `ens224.ini` — Segundo provedor com IP público na loopback (`lo1`), restrito
   apenas a `gre` e `wireguard`, com faixa de portas UDP de entrada definida;
4. `eth1-cloud.ini` — Interface em nuvem atrás de NAT 1:1 (`dnat4`) onde a VPC
   só passa TCP/UDP e há bloqueio seletivo de `wireguard` (`udp,tcp,-wireguard`);
5. `vlan10.ini` — Rede local privada confiável em camada 2 direta compartilhada
   com outros servidores no mesmo datacenter (`dc-sp-vlan10`).

### 9.1 Conteúdo dos arquivos `.ini`

`/etc/railapp/vlinks/ens192-v4.ini`:
```ini
uuid=019e9ace-a992-79d2-9460-e33944a68428
type=wan4
group=isp-principal
provider=vivo
description=Transito IP principal IPv4
interface=ens192
bw_up=1000
bw_down=1000
local=198.18.7.2/30
gateway=198.18.7.1
```

`/etc/railapp/vlinks/ens192-v6.ini`:
```ini
uuid=019e9ace-a993-7411-8a12-91b2c3d4e5f6
group=isp-principal
provider=vivo
description=Transito IP principal IPv6
interface=ens192
bw_up=1000
bw_down=1000
local=2001:db8:128::2/64
gateway=2001:db8:128::1
```
*(Note que `type` e `protocols` foram omitidos em `ens192-v6.ini`, sendo
resolvidos respectivamente como `"wan6"` e `"all"`.)*

`/etc/railapp/vlinks/ens224.ini`:
```ini
uuid=019e9ad0-1100-7abc-8def-001122334455
type=loopback4
group=isp-contingencia
provider=claro
description=Link secundario com /32 na loopback
interface=ens224
mtu=1492
bw_up=300
bw_down=600
local=192.168.14.2/24
gateway=192.168.14.1
bind=198.18.8.17
protocols=gre,wireguard
udp_dports=51000-51090,52000
```

`/etc/railapp/vlinks/eth1-cloud.ini`:
```ini
uuid=019e9ad1-2200-7cc0-9111-66778899aabb
type=dnat4
group=cloud-vpc
provider=aws
description=Saida VPC com Elastic IP NAT 1:1 sem WireGuard
interface=eth1
mtu=9001
local=10.0.1.10/24
gateway=10.0.1.1
endpoint=203.0.113.20
protocols=udp,tcp,-wireguard
udp_sports=40000-49999
udp_dports=51000-51199
tcp_dports=443,8443
```

`/etc/railapp/vlinks/vlan10.ini`:
```ini
uuid=019e9ad2-3300-7ee1-a222-ccddeeff0011
type=lan4
network=dc-sp-vlan10
trusted=on
group=lan-interna
description=VLAN L2 direta entre servidores do rack SP1
interface=vlan10
mtu=9000
bw_up=10000
bw_down=10000
local=10.10.0.2/24
```

### 9.2 Objeto JSON montado pelo carregador

```json
{
  "ens192-v4": {
    "name": "ens192-v4",
    "uuid": "019e9ace-a992-79d2-9460-e33944a68428",
    "status": "on",
    "type": "wan4",
    "network": "internet",
    "direction": "both",
    "trusted": false,
    "group": "isp-principal",
    "provider": "vivo",
    "description": "Transito IP principal IPv4",
    "interface": "ens192",
    "mtu": 1500,
    "bw_up": 1000,
    "bw_down": 1000,
    "local": "198.18.7.2/30",
    "gateway": "198.18.7.1",
    "bind": "198.18.7.2",
    "endpoint": "198.18.7.2",
    "protocols": "all",
    "udp_sports": "",
    "udp_dports": "",
    "tcp_sports": "",
    "tcp_dports": ""
  },
  "ens192-v6": {
    "name": "ens192-v6",
    "uuid": "019e9ace-a993-7411-8a12-91b2c3d4e5f6",
    "status": "on",
    "type": "wan6",
    "network": "internet",
    "direction": "both",
    "trusted": false,
    "group": "isp-principal",
    "provider": "vivo",
    "description": "Transito IP principal IPv6",
    "interface": "ens192",
    "mtu": 1500,
    "bw_up": 1000,
    "bw_down": 1000,
    "local": "2001:db8:128::2/64",
    "gateway": "2001:db8:128::1",
    "bind": "2001:db8:128::2",
    "endpoint": "2001:db8:128::2",
    "protocols": "all",
    "udp_sports": "",
    "udp_dports": "",
    "tcp_sports": "",
    "tcp_dports": ""
  },
  "ens224": {
    "name": "ens224",
    "uuid": "019e9ad0-1100-7abc-8def-001122334455",
    "status": "on",
    "type": "loopback4",
    "network": "internet",
    "direction": "both",
    "trusted": false,
    "group": "isp-contingencia",
    "provider": "claro",
    "description": "Link secundario com /32 na loopback",
    "interface": "ens224",
    "mtu": 1492,
    "bw_up": 300,
    "bw_down": 600,
    "local": "192.168.14.2/24",
    "gateway": "192.168.14.1",
    "bind": "198.18.8.17",
    "endpoint": "198.18.8.17",
    "protocols": "gre4,wireguard4",
    "udp_sports": "",
    "udp_dports": "51000-51090,52000",
    "tcp_sports": "",
    "tcp_dports": ""
  },
  "eth1-cloud": {
    "name": "eth1-cloud",
    "uuid": "019e9ad1-2200-7cc0-9111-66778899aabb",
    "status": "on",
    "type": "dnat4",
    "network": "internet",
    "direction": "both",
    "trusted": false,
    "group": "cloud-vpc",
    "provider": "aws",
    "description": "Saida VPC com Elastic IP NAT 1:1 sem WireGuard",
    "interface": "eth1",
    "mtu": 9001,
    "bw_up": 0,
    "bw_down": 0,
    "local": "10.0.1.10/24",
    "gateway": "10.0.1.1",
    "bind": "10.0.1.10",
    "endpoint": "203.0.113.20",
    "protocols": "bareudp4,fou4,geneve4,gue4,ipsec-natt4,l2tp4,openvpn-udp4,tcp4,vxlan4",
    "udp_sports": "40000-49999",
    "udp_dports": "51000-51199",
    "tcp_sports": "",
    "tcp_dports": "443,8443"
  },
  "vlan10": {
    "name": "vlan10",
    "uuid": "019e9ad2-3300-7ee1-a222-ccddeeff0011",
    "status": "on",
    "type": "lan4",
    "network": "dc-sp-vlan10",
    "direction": "both",
    "trusted": true,
    "group": "lan-interna",
    "provider": "",
    "description": "VLAN L2 direta entre servidores do rack SP1",
    "interface": "vlan10",
    "mtu": 9000,
    "bw_up": 10000,
    "bw_down": 10000,
    "local": "10.10.0.2/24",
    "gateway": "",
    "bind": "10.10.0.2",
    "endpoint": "10.10.0.2",
    "protocols": "all",
    "udp_sports": "",
    "udp_dports": "",
    "tcp_sports": "",
    "tcp_dports": ""
  }
}
```

---

### 9.3 Exemplo de servidor *dual-stack* assimétrico (`nat4` + `wan6`)

Cenário típico de acesso banda larga/empresarial com CGNAT em IPv4 (sem
qualquer possibilidade de receber conexões entrantes) e bloco IPv6 público
global no mesmo circuito físico (`group=fibra-isp`, `interface=eth0`).

`/etc/railapp/vlinks/eth0-v4.ini`:
```ini
uuid=019e9af0-1000-7000-8000-000000000001
type=nat4
group=fibra-isp
provider=brisanet
description=Saida IPv4 atras de CGNAT
interface=eth0
bw_up=250
bw_down=500
local=192.168.15.10/24
gateway=192.168.15.1
```

`/etc/railapp/vlinks/eth0-v6.ini`:
```ini
uuid=019e9af0-1000-7000-8000-000000000002
type=wan6
group=fibra-isp
provider=brisanet
description=Acesso IPv6 global direto
interface=eth0
bw_up=250
bw_down=500
local=2001:db8:cafe::10/64
gateway=fe80::1
```

Objeto JSON montado pelo carregador (observe em `eth0-v4` a imposição de
`"direction": "outbound"`, `"endpoint": ""`, `"udp_dports": ""`,
`"tcp_dports": ""` e o fato de `"protocols": "all"` em `nat4` abranger apenas
os protocolos L4 compatíveis com NAT — `udp4`, `tcp4` e `sctp4` — enquanto
`eth0-v6` opera com `"direction": "both"`, `"endpoint"` público e todos os
protocolos IPv6 liberados no mesmo `group`):

```json
{
  "eth0-v4": {
    "name": "eth0-v4",
    "uuid": "019e9af0-1000-7000-8000-000000000001",
    "status": "on",
    "type": "nat4",
    "network": "internet",
    "direction": "outbound",
    "trusted": false,
    "group": "fibra-isp",
    "provider": "brisanet",
    "description": "Saida IPv4 atras de CGNAT",
    "interface": "eth0",
    "mtu": 1500,
    "bw_up": 250,
    "bw_down": 500,
    "local": "192.168.15.10/24",
    "gateway": "192.168.15.1",
    "bind": "192.168.15.10",
    "endpoint": "",
    "protocols": "all",
    "udp_sports": "",
    "udp_dports": "",
    "tcp_sports": "",
    "tcp_dports": ""
  },
  "eth0-v6": {
    "name": "eth0-v6",
    "uuid": "019e9af0-1000-7000-8000-000000000002",
    "status": "on",
    "type": "wan6",
    "network": "internet",
    "direction": "both",
    "trusted": false,
    "group": "fibra-isp",
    "provider": "brisanet",
    "description": "Acesso IPv6 global direto",
    "interface": "eth0",
    "mtu": 1500,
    "bw_up": 250,
    "bw_down": 500,
    "local": "2001:db8:cafe::10/64",
    "gateway": "fe80::1",
    "bind": "2001:db8:cafe::10",
    "endpoint": "2001:db8:cafe::10",
    "protocols": "all",
    "udp_sports": "",
    "udp_dports": "",
    "tcp_sports": "",
    "tcp_dports": ""
  }
}
```
