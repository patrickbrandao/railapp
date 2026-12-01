# servers — Identificação, cadastro e inventário de servidores

> Especificação da identidade local (`/etc/machine-id` define `crid`), da posição geográfica local (`/etc/gps-location` define `gps`), do identificador sequencial (`id` / `srvid`), dos papéis na malha (`core`, `edge`, `satellite`), do endereçamento determinístico de loopback (`lo4` e `lo6`), dos arquivos `.ini`, do registro distribuído no `kvsync` e da representação JSON.
> Versão do documento: **0.4** · Data: 2026-12-01
>
> Este documento especifica a identificação e o inventário declarativo dos servidores da malha RailApp, servindo de base para `./specs/vlinks.md`, `./specs/tunnels.md` e `./specs/kvmesh.md` sobre `./specs/kvsync.md`. Não trata da implementação dos daemons de sincronização, de provisionamento no sistema operacional nem de protocolos de roteamento dinâmico.

As palavras **DEVE**, **NÃO DEVE**, **PODE** e **RECOMENDA-SE** têm o sentido
normativo usual: DEVE é obrigatório, PODE é opcional, RECOMENDA-SE é o
caminho preferido salvo motivo contrário.

---

## 1. Objetivo

A especificação de `servers` define como cada servidor participante da malha
RailApp estabelece sua identidade física/virtual local, obtém seu identificador
sequencial único no cluster, deriva seus endereços privados de *loopback* e
materializa localmente o inventário de servidores da malha:

- A identidade local da máquina (`crid`, 128 bits em 32 caracteres hexadecimais
  minúsculos) tem como **única fonte da verdade local** o arquivo
  `/etc/machine-id` do sistema operacional.
- A posição geográfica da máquina (`gps`, latitude e longitude em graus
  decimais) tem como **única fonte da verdade local** o arquivo obrigatório
  `/etc/gps-location`.
- O cadastro global de servidores tem como **única fonte da verdade da malha** a
  base distribuída `kvsync` (`./specs/kvsync.md`), eliminando a necessidade de
  um servidor controlador centralizado separado.
- O primeiro servidor inaugura a malha com a base vazia assumindo `id = 1`
  (`srvid = "001"`, `role = "core"`); os demais ingressam conectando-se a pelo
  menos um servidor existente, obtendo o próximo `id` livre (`1` a `999`),
  registrando-se no `kvsync` e descobrindo os demais membros.
- Todo servidor mantém um único arquivo `/etc/railapp/server.ini` com sua
  própria identificação local (sempre fiel a `/etc/machine-id` e ao `id`
  aprendido do `kvsync`) e um diretório `/etc/railapp/servers/<srvid>.ini` com o
  inventário espelhado de todos os servidores cadastrados na malha.

### 1.1 Fora do escopo

Este padrão **não** descreve e **não** define:

- **Topologia de conexões e descoberta de endpoints do `kvsync` (`kvmesh`).**
  Embora este documento defina a propriedade `role` (`"core"`, `"edge"` e
  `"satellite"`), as regras de manutenção das conexões de sincronia (`core` em
  *full-mesh* entre si, `edge` conectado apenas a servidores `core`, e
  `satellite` conectado a servidores `edge` até o limite padrão de 5 pares —
  exclusivamente para sincronização de chaves `kvsync`, sem relação com decisões
  de túneis) pertencem a `./specs/kvmesh.md`.
- **Declaração de links virtuais e túneis.** A ancoragem de caminhos IP locais
  pertence a `./specs/vlinks.md` e os enlaces/VPNs entre servidores pertencem a
  `./specs/tunnels.md`.
- **Configuração do sistema operacional e protocolos de roteamento dinâmico.**
  Declarar `lo4`, `lo6` e `asn` nos manifestos não cria interfaces *loopback* no
  kernel Linux nem inicia processos OSPF, Babel, BGP ou BFD; cabe ao subsistema
  provisionador e à especificação de roteamento consumir estes atributos (onde
  `lo4` atua como `router-id` e `asn > 0` habilita o BGP).

---

## 2. Conceitos

| Termo | Definição |
|---|---|
| **`server`** | Servidor Linux (físico, máquina virtual ou container de sistema) integrante da malha RailApp. |
| **`crid`** | Identificador único e persistente de 128 bits da máquina local, representado por 32 dígitos hexadecimais minúsculos sem hifens, extraído exclusivamente de `/etc/machine-id`. |
| **`gps`** | Posição geográfica do servidor no formato numérico `"<latitude>,<longitude>"` em graus decimais (WGS 84), extraída exclusivamente de `/etc/gps-location`. |
| **`id`** | Número inteiro sequencial único do servidor na malha (`1` a `999`; `0` localmente antes da associação). |
| **`srvid`** | Código textual fixo de 3 dígitos decimais com zeros à esquerda (`"001"` a `"999"`) derivado de `id`. |
| **`uuid`** | Identificador global único (UUIDv7 nível 3) do registro cadastral do servidor no `kvsync`. |
| **Papel (`role`)** | Classificação topológica do servidor para sincronia de chaves em `./specs/kvmesh.md`: `"core"`, `"edge"` ou `"satellite"`. |
| **Loopback IPv4 (`lo4`)** | Endereço IPv4 privado único (sem máscara) derivado deterministicamente de `id` dentro de `169.254.252.0/22`, usado como loopback `/32` e como `router-id`. |
| **Loopback IPv6 (`lo6`)** | Endereço IPv6 ULA privado único (sem máscara) derivado deterministicamente de `id` dentro de `fd00:169:254:255::/64`, usado como loopback `/128`. |
| **Inicialização (*bootstrap*)** | Ato inaugural em que o primeiro servidor inicia uma malha vazia no `kvsync`, registrando-se com `id = 1` (`srvid = "001"`) e `role = "core"`. |
| **Associação (*join*)** | Ato em que um novo servidor conecta-se a pelo menos um servidor existente da malha, sincroniza o `kvsync`, obtém o próximo `id` livre e registra-se. |
| **Ponta A / Ponta B** | Ordenação canônica obrigatória entre dois servidores distintos: Ponta A é sempre o de menor `id` (`srvidA < srvidB`) e Ponta B o de maior `id`. |

---

## 3. Identificadores e ordenação canônica

Cada servidor cadastrado na malha possui quatro identificadores complementares:

| Propriedade | Tipo JSON | Formato / Faixa | Descrição |
|---|---|---|---|
| `crid` | `string` | `^[0-9a-f]{32}$` | Identidade local de 128 bits extraída de `/etc/machine-id` (sem hifens, minúsculas). |
| `id` | `number` (int) | `1` a `999` *(`0` se não associado)* | Número sequencial único de cadastro do servidor na malha. |
| `srvid` | `string` | `"001"` a `"999"` *(`""` se `id == 0`)* | Representação textual fixa de 3 dígitos decimais de `id` (`^(?:00[1-9]\|0[1-9][0-9]\|[1-9][0-9]{2})$`, compatível com Go RE2). |
| `uuid` | `string` | UUIDv7 RFC 9562 (36 chars) | Identificador global único do registro cadastral do servidor. |

### 3.1 Identidade local de máquina (`crid` e `/etc/machine-id`)

1. **Fonte exclusiva da verdade local:** no servidor local, `crid` **DEVE** ser
   obtido exclusivamente da primeira linha do arquivo `/etc/machine-id` do
   sistema operacional, removendo espaços e quebras de linha nas extremidades.
2. **Formato canônico:** `crid` **DEVE** conter exatamente **32 caracteres
   hexadecimais ASCII minúsculos**, sem hifens nem prefixos (`^[0-9a-f]{32}$`),
   representando 128 bits.
3. **Normalização na leitura e valores inválidos:**
   - Letras maiúsculas (`A-F`) lidas de `/etc/machine-id` ou de arquivos `.ini`
     **DEVEM** ser convertidas para minúsculas (`a-f`);
   - Na leitura de arquivos `.ini` ou migrações legadas, caso o valor esteja
     formatado com hifens no padrão `8-4-4-4-12` (36 caracteres), os hifens
     **PODEM** ser removidos se os 32 caracteres restantes forem hexadecimais
     válidos;
   - O valor todo zerado (`00000000000000000000000000000000`), strings vazias ou
     com comprimento distinto de 32 dígitos hexadecimais são **inválidos**.
4. **Ausência de `/etc/machine-id`:** se `/etc/machine-id` não existir, estiver
   ilegível ou contiver valor inválido, o software **NÃO DEVE** inventar um
   `crid` aleatório em arquivo paralelo; **DEVE** registrar erro crítico no log
   e recusar inicialização ou associação até que `/etc/machine-id` seja
   regularizado no sistema operacional (ex.: `systemd-machine-id-setup`).
5. **Unicidade por máquina:** ambientes provisionados a partir de imagens ou
   clones de máquinas virtuais **DEVEM** possuir `/etc/machine-id` único por
   instância antes de ingressar na malha. Dois servidores ativos distintos
   **NÃO DEVEM** compartilhar o mesmo `crid`.
6. **Natureza não secreta:** como `/etc/machine-id` é publicamente legível por
   processos locais no Linux (`0444`) e replicado no inventário da malha, `crid`
   **NÃO DEVE** ser utilizado como senha, chave criptográfica ou token de
   autenticação (`Authorization: Bearer`).

### 3.1.1 Posição geográfica local (`gps` e `/etc/gps-location`)

1. **Presença obrigatória:** todo servidor da malha **DEVE** possuir o arquivo
   `/etc/gps-location` contendo sua posição geográfica. Assim como
   `/etc/machine-id`, o arquivo é mantido pelo operador/sistema operacional e
   **NÃO DEVE** ser criado, alterado nem removido pelo software RailApp.
2. **Fonte exclusiva da verdade local:** no servidor local, `gps` **DEVE** ser
   obtido exclusivamente da primeira linha de `/etc/gps-location`, removendo
   BOM, espaços e quebras de linha nas extremidades (demais linhas são
   ignoradas).
3. **Formato canônico:** `"<latitude>,<longitude>"` em graus decimais (WGS 84),
   formato exclusivamente numérico, obedecendo a (compatível com Go RE2):
   ```
   ^-?[0-9]{1,2}(\.[0-9]{1,15})?,-?[0-9]{1,3}(\.[0-9]{1,15})?$
   ```
   - `latitude` entre `-90` e `90`; `longitude` entre `-180` e `180`
     (negativo = Sul / Oeste);
   - separador decimal `.` e separador de campos `,`; exemplo:
     `-23.550520,-46.633308`;
   - **NÃO** são aceitos sinal `+`, notação exponencial, sufixos de hemisfério
     (`N`/`S`/`E`/`W`), graus/minutos/segundos nem altitude.
4. **Normalização na leitura:** espaços e tabulações ao redor da vírgula
   **DEVEM** ser removidos; os dígitos são preservados exatamente como
   declarados (sem arredondamento nem reformatação de casas decimais).
5. **Valores inválidos:** arquivo vazio, valor fora do formato ou das faixas, e
   a posição nula `0,0` (latitude e longitude ambas iguais a zero, típica de
   preenchimento fictício) são **inválidos**.
6. **Ausência de `/etc/gps-location`:** se o arquivo não existir, estiver
   ilegível ou contiver valor inválido, o software **NÃO DEVE** inventar nem
   estimar uma posição (ex.: por geolocalização de IP); **DEVE** registrar erro
   crítico no log e recusar inicialização dos serviços, o *bootstrap* e a
   associação até que o arquivo seja regularizado pelo operador, por exemplo:
   ```bash
   echo "-23.550520,-46.633308" > /etc/gps-location
   ```
7. **Natureza informativa:** `gps` descreve a localização física do servidor
   para inventário, mapas e ferramentas de administração; **NÃO** participa do
   endereçamento, da ordenação de pares nem do cálculo de métricas de
   roteamento. **RECOMENDA-SE** permissão `0644` pertencente a `root`.

### 3.2 Regra de formação de `id` e `srvid`

1. Em todo servidor registrado na malha (`/etc/railapp/servers/<srvid>.ini` e
   chaves `servers/<srvid>` no `kvsync`), `id` **DEVE** ser um inteiro
   estritamente compreendido entre `1` e `999` (`1 <= id <= 999`), suportando
   até **999 servidores** por malha/workspace.
2. Para `1 <= id <= 999`, `srvid` **DEVE** ser derivado deterministicamente de
   `id` com exatamente 3 dígitos ASCII decimais preenchidos com zeros à esquerda:
   - `id = 1` → `srvid = "001"`
   - `id = 42` → `srvid = "042"`
   - `id = 999` → `srvid = "999"`
3. Exclusivamente no arquivo de identidade local `/etc/railapp/server.ini` de um
   servidor que **ainda não realizou inicialização nem associação**, `id` assume
   `0` e `srvid` assume `""`.
4. A comparação lexicográfica ASCII entre quaisquer dois valores válidos de
   `srvid` (`"001"` a `"999"`) produz exatamente a mesma ordem numérica de seus
   respectivos `id`.

### 3.3 Identificador global do registro (`uuid`)

1. `uuid` identifica globalmente o registro cadastral do servidor em formato
   UUIDv7 canônico de 36 caracteres minúsculos (`xxxxxxxx-xxxx-7xxx-xxxx-xxxxxxxxxxxx`,
   variante RFC 9562).
2. Softwares que originam o cadastro do servidor (na inicialização ou na
   associação) **DEVEM** gerar `uuid` em **nível 3** (nanossegundos) com a
   biblioteca [`github.com/patrickbrandao/go-loghub-uuidv7`](https://github.com/patrickbrandao/go-loghub-uuidv7)
   (`uuidv7.Generate(uuidv7.Level3)`), ou implementação equivalente da mesma
   especificação.
3. Uma vez registrado no `kvsync`, o `uuid` do servidor **DEVE** ser preservado
   em atualizações cadastrais subsequentes do mesmo servidor (enquanto novas
   versões no envelope LogHub do `kvsync` recebem cada qual seu próprio
   `envelope.uuid` de versão conforme `./specs/kvsync.md`).

### 3.4 Ordenação canônica de par (Ponta A e Ponta B)

Em qualquer declaração simétrica que relacione dois servidores distintos da
malha (como em `./specs/tunnels.md`):

1. A **Ponta A** **DEVE** corresponder ao servidor de **menor `id`**
   (`srvidA < srvidB`).
2. A **Ponta B** **DEVE** corresponder ao servidor de **maior `id`**
   (`srvidA < srvidB`).
3. Não é permitido par onde ambos os lados apontem para o mesmo servidor
   (`srvidA == srvidB`), salvo se futura especificação definir enlaces locais
   entre *namespaces*.
4. Cada servidor determina localmente sua posição no par comparando seu próprio
   `id` (ou `srvid`) com o do servidor remoto:
   - se `meu_id < remoto_id`, o servidor local é a **Ponta A** (`local = A`, `remote = B`);
   - se `meu_id > remoto_id`, o servidor local é a **Ponta B** (`local = B`, `remote = A`).

---

## 4. Endereçamento determinístico de loopback (`lo4` e `lo6`)

Todo servidor associado (`1 <= id <= 999`) possui um endereço IPv4 privado
(`lo4`) e um endereço IPv6 ULA privado (`lo6`) exclusivos para sua interface de
*loopback*, calculados **exclusivamente de forma determinística a partir de
`id`**, sem possibilidade de *override* manual:

- Quando `id == 0` (servidor local ainda não associado em `server.ini`):
  `lo4 = ""` e `lo6 = ""`.
- Ambos são expressos no `.ini` e no JSON como **endereços IP puros sem máscara
  CIDR**; ao aplicá-los no sistema operacional, o subsistema provisionador
  configura `lo4` com prefixo `/32` e `lo6` com prefixo `/128`.

### 4.1 Endereço IPv4 de loopback e Router-ID (`lo4`)

Reserva-se o bloco **`169.254.252.0/22`** (`169.254.252.0` a
`169.254.255.255`, correspondente à faixa `tunnel_id` `16128`–`16383` reservada
em `./specs/tunnels.md` seção 6.4.1) exclusivamente para os endereços de
*loopback* dos até 999 servidores, eliminando qualquer colisão com os enlaces
`/30` dos túneis (`tunnel_id` `1` a `16127`):

1. Para `1 <= id <= 999`, calcula-se:
   $$O_3 = 252 + \lfloor \text{id} / 256 \rfloor, \qquad O_4 = \text{id} \bmod 256$$
2. Formato resultante:
   ```
   lo4 = "169.254.<O3>.<O4>"
   ```
3. Exemplos canônicos:
   - `id = 1` (`srvid = "001"`) → `lo4 = "169.254.252.1"`
   - `id = 255` (`srvid = "255"`) → `lo4 = "169.254.252.255"`
   - `id = 256` (`srvid = "256"`) → `lo4 = "169.254.253.0"` *(válido como host `/32` e `router-id`)*
   - `id = 512` (`srvid = "512"`) → `lo4 = "169.254.254.0"`
   - `id = 999` (`srvid = "999"`) → `lo4 = "169.254.255.231"`
   *(Nota: `169.254.252.0` e `169.254.255.232`–`169.254.255.255` permanecem sem uso.)*
4. **Identificador de roteador (`router-id`):** `lo4` constitui diretamente o
   `router-id` canônico de 32 bits do servidor nos protocolos de roteamento da
   malha (OSPFv2, OSPFv3, Babel e BGP).

### 4.2 Endereço IPv6 ULA de loopback (`lo6`)

Dentro do bloco IPv6 ULA privado `fd00:169:254::/48` da malha RailApp (onde
`fd00:169:254::/64` atende aos enlaces `/126` em `./specs/tunnels.md`), o
prefixo **`fd00:169:254:255::/64`** é dedicado aos endereços `/128` de
*loopback* dos servidores:

1. Seja `<H>` a representação hexadecimal minúscula **sem zeros à esquerda** de
   `id` (como `1 <= id <= 999`, `<H>` assume valores de `"1"` a `"3e7"`, cabendo
   em um único hexteto de 16 bits conforme a RFC 5952).
2. Formato resultante:
   ```
   lo6 = "fd00:169:254:255::<H>"
   ```
3. Exemplos canônicos:
   - `id = 1` (`H = "1"`) → `lo6 = "fd00:169:254:255::1"`
   - `id = 10` (`H = "a"`) → `lo6 = "fd00:169:254:255::a"`
   - `id = 42` (`H = "2a"`) → `lo6 = "fd00:169:254:255::2a"`
   - `id = 256` (`H = "100"`) → `lo6 = "fd00:169:254:255::100"`
   - `id = 999` (`H = "3e7"`) → `lo6 = "fd00:169:254:255::3e7"`

---

## 5. Arquivos locais e precedência da fonte da verdade

### 5.1 Estrutura de caminhos no servidor

| Caminho | Cardinalidade | Fonte da verdade | Papel |
|---|---|---|---|
| `/etc/machine-id` | Único por SO | Kernel / SO local | Fonte exclusiva do `crid` local. |
| `/etc/gps-location` | Único por SO (obrigatório) | Operador / SO local | Fonte exclusiva do `gps` local. |
| `/etc/railapp/server.ini` | Único no servidor | `/etc/machine-id` (`crid`) + `/etc/gps-location` (`gps`) + `kvsync` (`id` e cadastro) | Identificação e parâmetros do próprio servidor local. |
| `/etc/railapp/servers/<srvid>.ini` | 1 por servidor da malha | `kvsync` (`servers/<srvid>`) | Inventário local materializado de todos os servidores ativos da malha (inclui o próprio `<meu_srvid>.ini`). |

**RECOMENDA-SE** que `/etc/railapp/` e `/etc/railapp/servers/` possuam permissão
`0755` e que `/etc/railapp/server.ini` e `/etc/railapp/servers/*.ini` possuam
permissão `0644`, todos pertencentes a `root`, sendo gravados de forma atômica
(escrita em arquivo temporário oculto `.tmp` no mesmo diretório seguida de
`rename`).

### 5.2 Regras do diretório `/etc/railapp/servers/`

1. Se `/etc/railapp/servers/` não existir ou estiver vazio, o carregamento da
   coleção **DEVE** retornar um objeto JSON vazio (`{}`), sem erro.
2. O carregador **DEVE** inspecionar apenas arquivos regulares (ou *symlinks*
   que apontem para arquivos regulares) cujo nome termine exatamente em `.ini`
   (sensível a maiúsculas) e **não** comece com `.`. Subdiretórios e demais
   arquivos (ex.: `.bak`, `.swp`, `.001.ini.tmp`) **DEVEM** ser ignorados
   silenciosamente.
3. O nome base do arquivo (sem `.ini`) define `srvid` e **DEVE** obedecer
   estritamente à expressão regular (compatível com Go RE2):
   ```
   ^(?:00[1-9]|0[1-9][0-9]|[1-9][0-9]{2})$
   ```
   Isto é: `"001"` a `"999"`. Arquivos `.ini` com nome fora dessa faixa (ex.:
   `000.ini`, `1000.ini`, `server1.ini`) **DEVEM** ser ignorados com notificação
   no log.
4. Os arquivos válidos **DEVEM** ser processados em ordem lexicográfica
   crescente de `srvid` (`"001"` a `"999"`).

### 5.3 Regras de fidelidade de `/etc/railapp/server.ini`

1. `/etc/railapp/server.ini` **DEVE** refletir sempre o `crid` vigente em
   `/etc/machine-id`.
2. **Proteção contra clonagem de disco / troca de `machine-id`:** ao ler
   `/etc/railapp/server.ini`, o software **DEVE** comparar o `crid` declarado no
   arquivo com o `crid` lido de `/etc/machine-id`:
   - se `server.ini` não existir, cria-o (ou inicializa em memória) com o `crid`
     de `/etc/machine-id`, `id = 0` e os valores padrão da seção 6;
   - se `crid` em `server.ini` divergir de `/etc/machine-id` e `id == 0`,
     substitui `crid` pelo valor de `/etc/machine-id` e registra aviso no log;
   - se `crid` em `server.ini` divergir de `/etc/machine-id` e `id >= 1` (caso
     típico de VM clonada a partir de outro servidor já associado), o software
     **DEVE** impor imediatamente o `crid` de `/etc/machine-id`, redefinir o
     estado local para **não associado** (`id = 0`, `srvid = ""`, `lo4 = ""`,
     `lo6 = ""`, novo `uuid`), emitir alerta no log e **NÃO DEVE** sobrescrever
     no `kvsync` a chave `servers/<srvid>` pertencente ao `crid` anterior.
3. Enquanto `id == 0`, o administrador ou ferramenta de provisionamento **PODE**
   pré-declarar em `/etc/railapp/server.ini` os atributos desejados para o
   ingresso na malha (`role`, `name`, `hostname`, `address`, `description`,
   `asn`, `status`).
4. Uma vez associado ao `kvsync` (`1 <= id <= 999`), o `kvsync` torna-se a fonte
   da verdade: toda atualização recebida para o registro cujo `crid` seja igual
   ao `/etc/machine-id` local **DEVE** atualizar `/etc/railapp/server.ini` (bem
   como `/etc/railapp/servers/<meu_srvid>.ini`), importando sempre o `id` da
   base `kvsync`.
5. **Fidelidade de `gps`:** `/etc/railapp/server.ini` **DEVE** refletir sempre o
   `gps` vigente em `/etc/gps-location`; qualquer valor `gps` divergente
   declarado manualmente no arquivo é ignorado e substituído. Quando o servidor
   já está associado e o `gps` do seu registro `servers/<srvid>` no `kvsync`
   divergir de `/etc/gps-location` (ex.: arquivo alterado pelo operador, ou
   registro anterior à versão `0.4` deste documento), o próprio servidor
   **DEVE** republicar seu registro com o `gps` local, preservando os demais
   campos. Nenhum outro servidor ou ferramenta administrativa **DEVE** alterar o
   `gps` de um registro alheio.

### 5.4 Formato sintático dos arquivos `.ini`

Tanto `/etc/railapp/server.ini` quanto `/etc/railapp/servers/<srvid>.ini` usam
formato plano (*sectionless*) em UTF-8, idêntico a `./specs/vlinks.md` e
`./specs/tunnels.md`:

```ini
# Servidor 001 - Core Matriz SP
uuid=019e9a00-1000-7000-8000-000000000001
crid=60c0ffeec0ffeec0ffeec0ffeec0ffee
id=1
srvid=001
status=on
role=core
name=sp-core-01
hostname=sp-core-01.rail.example.net
address=198.18.7.2,2001:db8:128::2,sp-core-01.rail.example.net
description=Roteador core principal Datacenter SP
asn=65001
lo4=169.254.252.1
lo6=fd00:169:254:255::1
gps=-23.550520,-46.633308
```

Regras sintáticas:

1. **Sem cabeçalhos de seção:** linhas iniciadas por `[` **DEVEM** ser ignoradas
   com notificação no log, prosseguindo-se a leitura.
2. **Quebras de linha:** `\n` (LF) e `\r\n` (CRLF) **DEVEM** ser aceitos.
3. **Linhas em branco e comentários:** linhas vazias ou cujo primeiro caractere
   não-branco seja `#` ou `;` **DEVEM** ser ignoradas. Não existem comentários
   *inline* após `=`.
4. **Declaração `variavel=valor`:** dividida no **primeiro** caractere `=`:
   - Espaços e tabulações ao redor de `variavel` e de `valor` **DEVEM** ser
     removidos (*trim*);
   - Um par externo correspondente de aspas duplas (`"..."`) ou simples
     (`'...'`) em `valor` **DEVE** ser removido;
   - Linhas sem `=` ou com caracteres de controle (`U+0000`–`U+001F` e `U+007F`)
     **DEVEM** ser ignoradas com notificação no log.
5. **Nomes de variáveis:** sempre em minúsculas (`^[a-z][a-z0-9_]*$`). Variáveis
   desconhecidas **DEVEM** ser ignoradas com notificação no log.
6. **Chaves repetidas:** prevalece a última ocorrência válida, com notificação
   de duplicidade no log.

---

## 6. Propriedades do `server`

Todo objeto `server` no JSON possui **exatamente 14 propriedades**. Nenhum campo
assume `null`: strings vazias ou ainda não atribuídas usam `""` e inteiros
inativos usam `0`.

### 6.1 Resumo das propriedades

| Propriedade | Tipo JSON | Padrão / Origem | Resumo |
|---|---|---|---|
| `srvid` | `string` | *(derivado de `id` ou nome do `.ini`)* | Código de 3 dígitos (`"001"`–`"999"`, ou `""` se `id == 0`). |
| `id` | `number` (int) | `0` *(local s/ cadastro)* ou `1`–`999` | Identificador numérico sequencial único na malha. |
| `uuid` | `string` | *(UUIDv7 nível 3 gerado)* | Identificador global único UUIDv7 do cadastro do servidor. |
| `crid` | `string` | *(de `/etc/machine-id`)* | Identificador de máquina de 128 bits (`^[0-9a-f]{32}$`). |
| `status` | `string` | `"on"` | Estado administrativo do servidor: `"on"` ou `"off"`. |
| `role` | `string` | `"satellite"` *(`"core"` em `id == 1`)* | Papel na topologia de sincronia: `"core"`, `"edge"` ou `"satellite"`. |
| `name` | `string` | `"srv-<srvid>"` *(ou `""` se `id == 0`)* | Nome curto (*slug*) amigável do servidor. |
| `hostname` | `string` | `""` | Nome DNS completo (FQDN) ou hostname do servidor. |
| `address` | `string` | `""` | Lista CSV de endereços alcançáveis do servidor para sincronia `kvsync`/`kvmesh` (IPv4, IPv6, DNS, com `:porta` opcional; padrão `48100`). |
| `description` | `string` | `""` | Descrição livre em linha única (`0` a `255` bytes). |
| `asn` | `number` (int) | `0` | Número de Sistema Autônomo BGP (`0` = BGP desativado). |
| `lo4` | `string` | *(calculado de `id`)* | Endereço IPv4 de loopback sem máscara (`router-id`). |
| `lo6` | `string` | *(calculado de `id`)* | Endereço IPv6 ULA de loopback sem máscara. |
| `gps` | `string` | *(de `/etc/gps-location`)* | Posição geográfica `"<latitude>,<longitude>"` em graus decimais. |

---

### 6.2 Detalhamento das propriedades

#### `id` e `srvid`
- **Em `/etc/railapp/servers/<srvid>.ini`:** `srvid` é extraído exclusivamente
  do nome do arquivo (`"001"` a `"999"`) e `id` é sua conversão inteira decimal
  (`1` a `999`). Caso o conteúdo interno do arquivo declare `id` ou `srvid`
  divergentes do nome do arquivo, prevalece o nome do arquivo com notificação no
  log.
- **Em `/etc/railapp/server.ini`:** `id` aceita inteiro de `0` a `999` (padrão
  `0`); se `1 <= id <= 999`, `srvid` é derivado de `id` conforme a seção 3.2
  (notificando no log se `srvid` no arquivo divergir); se `id == 0`, `srvid` é
  forçadamente `""`.

#### `uuid`
- **Formato:** UUIDv7 canônico de 36 caracteres em minúsculas.
- Se omitido ou inválido no `.ini`, o carregador gera um novo UUIDv7 nível 3 em
  minúsculas, registra no log e, se possuir permissão de escrita em
  `/etc/railapp/server.ini`, persiste `uuid=<novo-uuid>`.

#### `crid`
- **Formato:** `^[0-9a-f]{32}$` (seção 3.1), diferente de todos zeros.
- Em `/etc/railapp/server.ini`, é sempre imposto a partir de `/etc/machine-id`
  (seção 5.3).
- Em `/etc/railapp/servers/<srvid>.ini`, se ausente ou inválido assume `""` com
  erro no log (tornando o registro operacionalmente inapto na seção 8.2).

#### `status`
- **Valores válidos:** `"on"` ou `"off"` (*case-insensitive* no `.ini`,
  normalizado para minúsculas no JSON).
- **Padrão:** `"on"`.
- **Semântica:** `"off"` mantém o servidor e sua reserva de `id`, `lo4` e `lo6`
  no inventário da malha, mas sinaliza que ele está administrativamente em
  manutenção/inativo para orquestradores de malha e túneis.

#### `role`
- **Valores canônicos no JSON:** `"core"`, `"edge"` ou `"satellite"`.
- **Leitura tolerante no `.ini`:** comparação *case-insensitive*; a grafia
  `"satelite"` (com um único `l`) **DEVE** ser aceita como sinônimo na leitura e
  normalizada para `"satellite"` no JSON.
- **Padrão e imposição para `id == 1`:**
  - Para o servidor fundador `id == 1` (ou no evento de inicialização): se
    omitido ou inválido assume **`"core"`** (na inicialização da malha, o
    primeiro servidor **DEVE** ser `"core"`);
  - Para os demais servidores: padrão **`"satellite"`**.
- **Semântica arquitetural (especificada em `./specs/kvmesh.md`):** governa
  exclusivamente a topologia de conexões entre pares para sincronização de
  chaves do `kvsync` (sem interferir em políticas ou escolha de túneis):
  - **`"core"`:** servidores de núcleo; conectam-se entre si em *full-mesh*;
  - **`"edge"`:** servidores de distribuição; conectam-se apenas aos servidores
    `"core"` (atuando como clientes do núcleo e ponto de agregação para
    satélites);
  - **`"satellite"`:** servidores de ponta; conectam-se a servidores `"edge"`
    (não a todos, limitando-se por padrão ao máximo de `5` conexões).

#### `name`
- **Formato:** *slug* ASCII curto obedecendo a `^[a-z][a-z0-9-]{0,62}$` (1 a 63
  caracteres, iniciando por letra minúscula, seguido de letras minúsculas,
  dígitos e hífen, sem hífen duplo consecutivo obrigatório, mas **RECOMENDA-SE**
  evitar hífen final). Letras maiúsculas no `.ini` **PODEM** ser convertidas
  para minúsculas quando os demais caracteres forem válidos.
- **Padrão quando omitido ou inválido:**
  - `"srv-<srvid>"` quando `1 <= id <= 999` (ex.: `"srv-001"`, `"srv-042"`);
  - `""` quando `id == 0`.

#### `hostname`
- **Formato:** nome de host ou FQDN DNS em ASCII (`1` a `253` caracteres,
  composto por um ou mais rótulos separados por `.`, cada rótulo obedecendo a
  `^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`), ou `""`. Letras maiúsculas e um
  eventual ponto final (`example.com.`) **DEVEM** ser normalizados (minúsculas e
  remoção do `.` final).
- **Padrão:** `""` (durante os eventos de inicialização ou associação, caso
  `hostname` esteja vazio em `server.ini`, o software registrador **RECOMENDA-SE**
  preenchê-lo com o FQDN local obtido do sistema operacional, se válido).

#### `address`
- **Formato:** lista separada por vírgula (`,`) de um ou mais endereços
  alcançáveis do servidor para conexão de sincronia `kvsync`/`kvmesh` (ou `""`
  para servidores exclusivamente atrás de NAT sem endereço de entrada).
  Cada item pode ser:
  - IPv4 literal (`198.51.100.10` ou `198.51.100.10:48100`);
  - IPv6 literal canônico RFC 5952 (`2001:db8:128::2` ou `[2001:db8:128::2]:48100`);
  - Nome DNS / FQDN válido (`cloud01.example.net` ou `cloud01.example.net:48100`).
- **Normalização:** espaços ao redor das vírgulas são removidos, nomes DNS e
  IPv6 são convertidos para minúsculas canônicas, itens inválidos são ignorados
  com notificação no log e duplicatas são removidas preservando a ordem de
  prioridade declarada. Quando a porta for omitida, os consumidores assumem a
  porta padrão do `kvsync` (`48100`, conforme `./specs/kvmesh.md`).
- **Padrão:** `""` (na inicialização ou associação de um servidor alcançável,
  **RECOMENDA-SE** preencher `address` com seus IPs públicos/privados de gestão
  e/ou FQDN para descoberta imediata pelos demais nós da malha).

#### `description`
- **Formato:** texto UTF-8 livre em linha única, sem caracteres de controle
  (`U+0000`–`U+001F` e `U+007F`), de `0` a `255` bytes.
- **Padrão:** `""`.

#### `asn`
- **Formato:** inteiro decimal de 32 bits no intervalo `0` a `4294967294`,
  excluindo os valores reservados pela IANA RFC 7300 (`65535` e `4294967295`).
- **Padrão:** `0`.
- **Semântica:**
  - `0`: protocolo BGP **desativado** neste servidor;
  - `1` a `4294967294` (exceto `65535`): protocolo BGP **ativado** neste
    servidor sob o respectivo Autonomous System Number (permitindo cenários
    iBGP com mesmo ASN, eBGP com ASN privado de 16 bits `64512`–`65534` ou de
    32 bits `4200000000`–`4294967294`, conforme especificação de roteamento).
  - Valores negativos, não numéricos, `65535` ou `>= 4294967295` **DEVEM** ser
    rejeitados com notificação no log, assumindo `0`.

#### `lo4` e `lo6`
- **Origem:** sempre derivados deterministicamente de `id` pelas fórmulas da
  seção 4 (`""` quando `id == 0`).
- Caso um arquivo `.ini` ou carga externa declare `lo4` ou `lo6` diferentes do
  valor calculado para aquele `id`, o carregador **DEVE** ignorar o valor
  informado, notificar a divergência no log e impor o endereço derivado de `id`.

#### `gps`
- **Formato:** `"<latitude>,<longitude>"` em graus decimais (seção 3.1.1),
  diferente de `0,0`.
- Em `/etc/railapp/server.ini`, é sempre imposto a partir de
  `/etc/gps-location` (seção 5.3), inclusive enquanto `id == 0`.
- Em `/etc/railapp/servers/<srvid>.ini`, se ausente ou inválido assume `""` com
  notificação no log. Um registro com `gps == ""` permanece operacionalmente
  apto (seção 8.2), pois corresponde a um servidor que ainda não republicou seu
  cadastro após a adoção deste campo.

---

## 7. Registro distribuído no `kvsync` (Inicialização e Associação)

### 7.1 Convenção de chaves e envelope no `kvsync`

Os cadastros de servidores são armazenados e propagados segundo `./specs/kvsync.md`
com os seguintes parâmetros canônicos:

| Parâmetro `kvsync` | Valor / Regra |
|---|---|
| `space` / `payload.workspace` | `"railapp"` *(workspace padrão da malha; implementações PODEM permitir workspace customizado para isolar malhas distintas)* |
| `type` | `"kvsync.server"` |
| `payload.key` | `"servers/<srvid>"` (ex.: `"servers/001"`, `"servers/042"`) |
| `payload.status` | `1` = servidor cadastrado na malha; `0` = servidor removido da malha (`value: {}`) |
| `payload.value` | Objeto JSON contendo exatamente as 14 propriedades da seção 6 |

> Como o nome da chave é `"servers/<srvid>"`, a própria tabela de chaves vigentes
> do `kvsync` garante estruturalmente que jamais coexistirão dois objetos
> vigentes com o mesmo `srvid` em um servidor sincronizado.

### 7.2 Evento de Inicialização (*bootstrap* do servidor `001`)

A inicialização cria uma nova malha a partir do primeiro servidor:

1. **Pré-condições obrigatórias:**
   - `/etc/machine-id` válido (`crid`);
   - `/etc/gps-location` válido (`gps`);
   - O servidor local ainda não está associado (`id == 0` em `server.ini`);
   - O workspace `"railapp"` no banco `kvsync` local está **vazio de servidores**
     (não existe nenhuma chave com prefixo `"servers/"`, ativa ou deletada).
     Caso exista qualquer chave `"servers/*"`, a inicialização **DEVE** ser
     abortada com erro para impedir duplicidade de `id = 1` (*split-brain*).
2. **Execução:**
   - Atribui `id = 1` e `srvid = "001"`;
   - Impõe `role = "core"` (mesmo que `server.ini` estivesse com padrão
     `"satellite"`, pois toda malha exige ao menos um nó `"core"`);
   - Preserva ou gera `uuid` (UUIDv7 nível 3), preenche `name` (padrão
     `"srv-001"`), `hostname`, `address`, `description`, `asn`, calcula
     `lo4 = "169.254.252.1"` e `lo6 = "fd00:169:254:255::1"` e impõe `gps` de
     `/etc/gps-location`;
   - Grava o envelope inicial `servers/001` no `kvsync` local (`step = 0`);
   - Materializa `/etc/railapp/servers/001.ini` e atualiza
     `/etc/railapp/server.ini`.
   - **CLI padrão:** `railappctl server init` (ou execução automática no boot do
     `railapp-kvsync` quando configurado com `RAILAPP_BOOTSTRAP=1`).

### 7.3 Evento de Associação (*join* de demais servidores)

Qualquer servidor subsequente ingressa na malha conectando-se a pelo menos um
servidor já pertencente à malha (semente de associação):

1. **Sincronização prévia do inventário:**
   - Lê `crid` de `/etc/machine-id` e `gps` de `/etc/gps-location` (ambos
     obrigatórios; a associação **DEVE** ser abortada se qualquer um for
     inválido);
   - Conecta-se ao `kvsync` do servidor semente e baixa integralmente todas as
     chaves vigentes do prefixo `"servers/"` com inclusão de deletados
     (`GET /v1/ws/railapp/keys?prefix=servers/&deleted=1`, além de abrir o
     stream `/v1/stream` conforme `./specs/kvsync.md` seção 13).
2. **Reassociação idempotente por `crid`:**
   - Se já existir uma chave ativa (`payload.status == 1`) em `"servers/*"` cujo
     `value.crid` seja idêntico ao `crid` local, o servidor **reassume
     imediatamente** aquele `id`, `srvid` e `uuid` (sem alocar novo `id`).
3. **Seleção do próximo `id` livre (`1 <= id <= 999`):**
   - Caso o `crid` local não pertença a nenhum servidor ativo:
     1. Seleciona o **menor inteiro `id` entre `1` e `999`** cuja chave
        `"servers/<srvid>"` **nunca tenha existido** (ausente inclusive entre
        as chaves com `deleted=1`);
     2. Somente se todos os 999 números já tiverem histórico no workspace,
        seleciona o **menor inteiro `id` entre `1` e `999`** cuja chave vigente
        esteja deletada (`payload.status == 0`);
     3. Se todos os IDs de `1` a `999` estiverem ocupados por servidores ativos
        (`payload.status == 1`), a associação **DEVE** falhar informando
        esgotamento de capacidade da malha (`999` servidores).
4. **Publicação e resolução de concorrência (*claim*) em *join* paralelo:**
   - Monta o objeto `value` com o `id` selecionado (`lo4` e `lo6` calculados,
     `gps` de `/etc/gps-location`, `role`, `hostname`, `address` conforme
     `server.ini` ou padrões) e publica o
     envelope em `"servers/<srvid>"` enviando-o ao par semente;
   - Aguarda uma **janela de confirmação de `1,5s`** recebendo atualizações pelo
     stream e consultando `GET /v1/ws/railapp/keys/servers/<srvid>` no par
     semente;
   - Como o `kvsync` resolve escritas simultâneas na mesma chave pelo maior
     UUIDv7 de versão, se após a janela de confirmação a chave
     `"servers/<srvid>"` apresentar `value.crid != meu_crid` (outro servidor
     concorrente venceu aquele `id`), o servidor local **DEVE** aguardar um
     ***backoff* aleatório entre `200ms` e `1000ms`** e repetir automaticamente
     o passo 3 escolhendo o próximo `id` livre antes de gravar o `id` definitivo
     em `/etc/railapp/server.ini`.
   - **CLI padrão:** `railappctl server join --seed <host[:porta]>` (ou execução
     automática no boot do `railapp-kvsync` via `RAILAPP_SEED=<host[:porta]>`).
5. **Materialização e descoberta da malha:**
   - Confirmada a posse de `"servers/<srvid>"` (`value.crid == meu_crid`), o
     sincronizador grava `/etc/railapp/server.ini` e materializa todos os
     registros ativos em `/etc/railapp/servers/<srvid>.ini`;
   - A partir do inventário descoberto, o servidor estabelece e mantém as
     conexões de sincronia correspondentes ao seu `role` conforme
     `./specs/kvmesh.md`.

### 7.4 Materialização contínua (`kvsync` → `/etc/railapp/servers/*.ini` e `server.ini`)

Sempre que o estado vigente das chaves `"servers/*"` mudar no banco `kvsync`
local:

1. Para cada chave `"servers/<srvid>"` com `payload.status == 1` e `value`
   válido: grava/atualiza atomicamente `/etc/railapp/servers/<srvid>.ini`.
2. Para cada chave `"servers/<srvid>"` com `payload.status == 0` (deletada) ou
   arquivo `<srvid>.ini` órfão sem chave ativa correspondente no `kvsync`
   sincronizado: remove `/etc/railapp/servers/<srvid>.ini`.
3. Para o registro ativo cujo `value.crid` coincida com o `/etc/machine-id`
   local: sincroniza também `/etc/railapp/server.ini` (caso haja anomalia de
   dois registros ativos com o mesmo `crid`, prevalece o de menor `id` com
   alerta crítico de duplicidade no log).
4. Se o `gps` desse registro local divergir de `/etc/gps-location`, o servidor
   republica `"servers/<meu_srvid>"` com o `gps` local (seção 5.3, item 5).

---

## 8. Regras de carregamento, resolução e elegibilidade

### 8.1 Ordem determinística de resolução de um arquivo `.ini`

O carregador **DEVE** ser tolerante a falhas por propriedade (registrando
ocorrências inválidas no log e aplicando o padrão correspondente, sem descartar
arquivos cujo nome seja válido), resolvendo os campos nesta ordem:

1. **Identidade local (`crid`) e `id` / `srvid`:**
   - Ao carregar `/etc/railapp/server.ini`: lê `crid` obrigatoriamente de
     `/etc/machine-id` e `gps` obrigatoriamente de `/etc/gps-location` (falha
     de qualquer um aborta o carregamento) e aplica a verificação anti-clonagem da seção 5.3 sobre
     `id` (`0` a `999`, padrão `0`) e `srvid` (`""` se `id == 0`, ou 3 dígitos
     de `id`).
   - Ao carregar `/etc/railapp/servers/<srvid>.ini`: extrai `srvid` e `id`
     (`1` a `999`) exclusivamente do nome do arquivo; valida `crid` do conteúdo
     (`^[0-9a-f]{32}$` não zerado, ou `""` com erro no log).
2. **`uuid`:** valida como UUIDv7 canônico em minúsculas; se omitido ou inválido,
   gera novo UUIDv7 nível 3 (persistindo se for `server.ini` com permissão de
   escrita).
3. **`status` e `role`:**
   - `status`: `"on"` (padrão) ou `"off"`;
   - `role`: normaliza `"satelite"` → `"satellite"`; valida contra `"core"`,
     `"edge"`, `"satellite"` (padrão `"core"` quando `id == 1`, `"satellite"`
     nos demais).
4. **`name`, `hostname`, `address`, `description` e `asn`:**
   - `name`: valida `^[a-z][a-z0-9-]{0,62}$`; se omitido ou inválido, assume
     `"srv-<srvid>"` quando `id >= 1` ou `""` quando `id == 0`;
   - `hostname`: normaliza para minúsculas sem ponto final e valida sintaxe DNS
     RFC 1123 (padrão `""`);
   - `address`: normaliza lista CSV de IPv4, IPv6 canônico RFC 5952 ou DNS
     (com `:porta` opcional), ignorando itens inválidos com log e removendo
     duplicatas (padrão `""`);
   - `description`: valida UTF-8 sem caracteres de controle até `255` bytes
     (padrão `""`);
   - `asn`: valida inteiro `0` a `4294967294` exceto `65535` (padrão `0`).
5. **`lo4` e `lo6`:**
   - Se `id == 0`, impõe `lo4 = ""` e `lo6 = ""`;
   - Se `1 <= id <= 999`, calcula deterministicamente `lo4` (seção 4.1) e `lo6`
     (seção 4.2), ignorando e notificando no log qualquer valor divergente
     presente no `.ini`.
6. **`gps`:**
   - Em `/etc/railapp/server.ini`: impõe o valor de `/etc/gps-location`;
   - Em `/etc/railapp/servers/<srvid>.ini`: valida o formato da seção 3.1.1
     (padrão `""` com notificação no log quando ausente ou inválido).

### 8.2 Elegibilidade operacional de um servidor

Um registro de servidor em `/etc/railapp/servers/` é considerado
**operacionalmente apto** para participação ativa na malha quando satisfaz
simultaneamente:

1. `status == "on"`;
2. `1 <= id <= 999` e `srvid` correspondente (`"001"` a `"999"`);
3. `uuid != ""` e `crid != ""` (32 dígitos hexadecimais válidos, sem colisão de
   `crid` com outro servidor de menor `id` no inventário);
4. `lo4 != ""` e `lo6 != ""`.

> `gps` **não** é critério de elegibilidade: a obrigatoriedade de
> `/etc/gps-location` é imposta localmente em cada servidor (seção 3.1.1), e um
> registro remoto com `gps == ""` não é removido da malha.

---

## 9. Estrutura JSON resultante

### 9.1 Identidade local (`/etc/railapp/server.ini`)

O carregamento de `/etc/railapp/server.ini` produz um **único objeto JSON** com
as **14 propriedades**:

```json
{
  "srvid": "001",
  "id": 1,
  "uuid": "019e9a00-1000-7000-8000-000000000001",
  "crid": "60c0ffeec0ffeec0ffeec0ffeec0ffee",
  "status": "on",
  "role": "core",
  "name": "sp-core-01",
  "hostname": "sp-core-01.rail.example.net",
  "address": "198.18.7.2,2001:db8:128::2,sp-core-01.rail.example.net",
  "description": "Roteador core principal Datacenter SP",
  "asn": 65001,
  "lo4": "169.254.252.1",
  "lo6": "fd00:169:254:255::1",
  "gps": "-23.550520,-46.633308"
}
```

### 9.2 Inventário da malha (`/etc/railapp/servers/`)

A coleção carregada de `/etc/railapp/servers/` **DEVE** ser representada por um
**objeto JSON** indexado por `srvid` (`"001"` a `"999"`), onde cada valor possui
todas as **14 propriedades**:

```json
{
  "<srvid>": {
    "srvid": "<string:001..999>",
    "id": 1,
    "uuid": "<string:uuidv7>",
    "crid": "<string:32hex>",
    "status": "on",
    "role": "core",
    "name": "srv-001",
    "hostname": "",
    "address": "",
    "description": "",
    "asn": 0,
    "lo4": "169.254.252.1",
    "lo6": "fd00:169:254:255::1",
    "gps": "-23.550520,-46.633308"
  }
}
```

---

## 10. Exemplos completos

Considere uma malha com três servidores cadastrados (`001`, `002` e `042`) e um
quarto servidor recém-instalado ainda não associado.

### 10.1 Servidor local antes da associação (`id == 0`)

`/etc/machine-id`:
```text
7a11c0de88994455aabbccddeeff0044
```

`/etc/gps-location`:
```text
-22.905560,-47.060830
```

`/etc/railapp/server.ini` (pré-associação):
```ini
role=satellite
name=filial-campinas-01
hostname=cps01.rail.example.net
description=Ponta CGNAT filial Campinas
```

Objeto JSON local carregado de `/etc/railapp/server.ini` antes da associação:
```json
{
  "srvid": "",
  "id": 0,
  "uuid": "019e9c10-5500-7a00-8b00-112233445566",
  "crid": "7a11c0de88994455aabbccddeeff0044",
  "status": "on",
  "role": "satellite",
  "name": "filial-campinas-01",
  "hostname": "cps01.rail.example.net",
  "address": "",
  "description": "Ponta CGNAT filial Campinas",
  "asn": 0,
  "lo4": "",
  "lo6": "",
  "gps": "-22.905560,-47.060830"
}
```

### 10.2 Diretório `/etc/railapp/servers/` em servidor sincronizado

`/etc/railapp/servers/001.ini`:
```ini
uuid=019e9a00-1000-7000-8000-000000000001
crid=60c0ffeec0ffeec0ffeec0ffeec0ffee
id=1
srvid=001
status=on
role=core
name=sp-core-01
hostname=sp-core-01.rail.example.net
address=198.18.7.2,2001:db8:128::2,sp-core-01.rail.example.net
description=Core principal Datacenter SP1
asn=65001
lo4=169.254.252.1
lo6=fd00:169:254:255::1
gps=-23.550520,-46.633308
```

`/etc/railapp/servers/002.ini`:
```ini
uuid=019e9a05-2000-7111-8222-000000000002
crid=a0c0ffeec0ffeec0ffeec0ffeec0ffee
id=2
srvid=002
status=on
role=edge
name=rj-edge-01
hostname=rj-edge-01.rail.example.net
address=198.18.8.17,rj-edge-01.rail.example.net
description=Agregador regional Rio de Janeiro
asn=65001
lo4=169.254.252.2
lo6=fd00:169:254:255::2
gps=-22.906847,-43.172897
```

`/etc/railapp/servers/042.ini`:
```ini
uuid=019e9a20-3000-7333-9444-000000000042
crid=40c0ffeec0ffeec0ffeec0ffeec0ffee
id=42
srvid=042
status=on
role=satellite
hostname=loja-bh-42.rail.example.net
description=Unidade satelite BH (somente IGP/Babel, sem BGP)
asn=0
lo4=169.254.252.42
lo6=fd00:169:254:255::2a
gps=-19.916681,-43.934493
```

### 10.3 Objeto JSON montado de `/etc/railapp/servers/`

```json
{
  "001": {
    "srvid": "001",
    "id": 1,
    "uuid": "019e9a00-1000-7000-8000-000000000001",
    "crid": "60c0ffeec0ffeec0ffeec0ffeec0ffee",
    "status": "on",
    "role": "core",
    "name": "sp-core-01",
    "hostname": "sp-core-01.rail.example.net",
    "address": "198.18.7.2,2001:db8:128::2,sp-core-01.rail.example.net",
    "description": "Core principal Datacenter SP1",
    "asn": 65001,
    "lo4": "169.254.252.1",
    "lo6": "fd00:169:254:255::1",
    "gps": "-23.550520,-46.633308"
  },
  "002": {
    "srvid": "002",
    "id": 2,
    "uuid": "019e9a05-2000-7111-8222-000000000002",
    "crid": "a0c0ffeec0ffeec0ffeec0ffeec0ffee",
    "status": "on",
    "role": "edge",
    "name": "rj-edge-01",
    "hostname": "rj-edge-01.rail.example.net",
    "address": "198.18.8.17,rj-edge-01.rail.example.net",
    "description": "Agregador regional Rio de Janeiro",
    "asn": 65001,
    "lo4": "169.254.252.2",
    "lo6": "fd00:169:254:255::2",
    "gps": "-22.906847,-43.172897"
  },
  "042": {
    "srvid": "042",
    "id": 42,
    "uuid": "019e9a20-3000-7333-9444-000000000042",
    "crid": "40c0ffeec0ffeec0ffeec0ffeec0ffee",
    "status": "on",
    "role": "satellite",
    "name": "srv-042",
    "hostname": "loja-bh-42.rail.example.net",
    "address": "",
    "description": "Unidade satelite BH (somente IGP/Babel, sem BGP)",
    "asn": 0,
    "lo4": "169.254.252.42",
    "lo6": "fd00:169:254:255::2a",
    "gps": "-19.916681,-43.934493"
  }
}
```

### 10.4 Exemplo de envelope `kvsync` correspondente (`servers/001`)

```json
{
  "uuid": "019e9a00-1001-7410-9a11-778899aabbcc",
  "from": "019e9a00-0050-7100-8000-111122223333",
  "space": "railapp",
  "type": "kvsync.server",
  "level": 9,
  "sid": 0,
  "step": 0,
  "event": {
    "uts": 1795824000,
    "sub": 125000000,
    "iso": "2026-11-28T00:00:00.125Z"
  },
  "payload": {
    "workspace": "railapp",
    "key": "servers/001",
    "status": 1,
    "value": {
      "srvid": "001",
      "id": 1,
      "uuid": "019e9a00-1000-7000-8000-000000000001",
      "crid": "60c0ffeec0ffeec0ffeec0ffeec0ffee",
      "status": "on",
      "role": "core",
      "name": "sp-core-01",
      "hostname": "sp-core-01.rail.example.net",
      "address": "198.18.7.2,2001:db8:128::2,sp-core-01.rail.example.net",
      "description": "Core principal Datacenter SP1",
      "asn": 65001,
      "lo4": "169.254.252.1",
      "lo6": "fd00:169:254:255::1",
      "gps": "-23.550520,-46.633308"
    }
  }
}
```
