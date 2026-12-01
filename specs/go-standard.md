# go-standard — Padrão de desenvolvimento Go, systemd e bibliotecas LogHub

> Especificação normativa da linguagem de implementação, ciclo de vida sob `systemd` e integração obrigatória com `go-loghub-ident` e `go-loghub-uuidv7`.
> Versão do documento: **0.4** · Data: 2026-12-01
>
> Este documento aplica-se transversalmente a todos os binários, daemons e ferramentas de linha de comando desenvolvidos para o ecossistema RailApp.

As palavras **DEVE**, **NÃO DEVE**, **PODE** e **RECOMENDA-SE** têm o sentido
normativo usual: DEVE é obrigatório, PODE é opcional, RECOMENDA-SE é o
caminho preferido salvo motivo contrário.

---

## 1. Objetivo

Padronizar a construção e a operação dos softwares do RailApp nos servidores
Linux da malha sobre três diretrizes obrigatórias:

1. **Linguagem única:** todos os softwares do RailApp **DEVEM** ser escritos em
   **Go** (`>= 1.22`).
2. **Supervisão pelo `systemd`:** todos os programas de serviço do RailApp nos
   servidores **DEVEM** ser disparados e supervisionados pelo **`systemd`**.
3. **Compatibilidade nativa com o ecossistema LogHub:** todos os programas
   **DEVEM** ser compatíveis e integrados com as bibliotecas oficiais:
   - [`github.com/patrickbrandao/go-loghub-ident`](https://github.com/patrickbrandao/go-loghub-ident)
   - [`github.com/patrickbrandao/go-loghub-uuidv7`](https://github.com/patrickbrandao/go-loghub-uuidv7)

---

## 2. Padrão de linguagem e compilação (Go)

1. **Exclusividade do Go:** daemons de sincronia (`kvsync` / `kvmesh`), leitores
   e validadores de manifestos (`servers`, `vlinks`, `tunnels`), provisionadores
   de interfaces/roteamento, coletores de telemetria (*beacon*) e utilitários
   CLI do RailApp **DEVEM** ser implementados em Go, requerendo **Go 1.22 ou
   superior**.
2. **Vedação de linguagens interpretadas em runtime:** scripts em Python, Shell
   ou outras linguagens **NÃO DEVEM** implementar serviços residentes, APIs ou
   reconciliadores da malha (admitindo-se scripts auxiliares apenas em tarefas
   externas de compilação e *deploy*).
3. **Binários autossuficientes e SQLite em Go puro:**
   - Todos os binários **DEVEM** compilar com `CGO_ENABLED=0` gerando executáveis
     Linux estáticos sem dependência de bibliotecas dinâmicas da distribuição
     (incluindo *cross-compile* `GOOS=linux GOARCH=amd64 CGO_ENABLED=0`);
   - Para persistência SQLite (`./specs/kvsync.md`), **DEVE-SE** utilizar driver
     em Go puro (ex.: `modernc.org/sqlite`), evitando drivers dependentes de CGO
     como `mattn/go-sqlite3`;
   - Os executáveis **DEVEM** ser instalados em caminho absoluto padronizado
     (`/usr/local/bin/railapp-*`, propriedade `root:root`, permissão `0755`).
4. **Estrutura do repositório Go (`./apps/`):**
   - O repositório utiliza um único `go.mod` na raiz (monorepo Go), com pacotes
     compartilhados em `./pkg/` (ex.: `pkg/ini`, `pkg/servers`, `pkg/vlinks`,
     `pkg/tunnels`, `pkg/kvsync`, `pkg/kvmesh`, `pkg/netprov`);
   - **Todos os programas Go** (daemons e CLIs) **DEVEM** residir em subpastas
     próprias dentro de `./apps/<nome>/` (cada qual com seu `main.go`):
     - `./apps/railapp-kvsync/` — daemon `kvsync` + orquestrador `kvmesh` +
       materializador contínuo de `/etc/railapp/`;
     - `./apps/railapp-netd/` — daemon provisionador de rede Linux (loopbacks
       `lo4`/`lo6` e túneis via `netlink`/`wgctrl`);
     - `./apps/railapp-ospf/` — daemon de sondagem unidirecional de latência
       (*ping-pong* 3-way) e controle dinâmico OSPFv2/OSPFv3 + BFD sobre FRR
       (`./specs/ospf.md`);
     - `./apps/railappctl/` — ferramenta CLI administrativa (`server init`,
       `server join`, `discover-vlinks`, `validate`, `status`, `peers`, `ospf`,
       etc.).
5. **Execução em primeiro plano e sinais POSIX:**
   - Os programas **NÃO DEVEM** realizar *fork/daemonize* próprio; **DEVEM**
     executar em *foreground* sob controle direto do `systemd`;
   - Todo serviço **DEVE** interceptar `SIGTERM` e `SIGINT` (ex.: via
     `signal.NotifyContext`) para encerramento gracioso de conexões, *streams* e
     escritas pendentes em disco;
   - Serviços orientados a manifestos em `/etc/railapp/` **PODEM** aceitar
     `SIGHUP` (`ExecReload=/bin/kill -HUP $MAINPID`) para releitura sem perda de
     estado.

---

## 3. Identidade de software com `go-loghub-ident`

Todo programa Go do RailApp **DEVE** utilizar a biblioteca
[`github.com/patrickbrandao/go-loghub-ident`](https://github.com/patrickbrandao/go-loghub-ident)
(`import lhident "github.com/patrickbrandao/go-loghub-ident"`) para resolver e
expor sua identidade de execução e sua localização física/lógica.

### 3.1 Contrato de inicialização

1. `lhident.Initialize()` **DEVE** ser chamada **uma única vez**, logo no início
   de `main()`, **antes** da criação de qualquer *goroutine* que consulte os
   *getters* da biblioteca.
2. Nenhum pacote interno ou biblioteca auxiliar deve chamar `lhident.Initialize()`
   por conta própria (uma segunda invocação encerra o processo com código `112`).
3. Bibliotecas internas que dependam da identidade já resolvida **PODEM**
   verificar `lhident.IsInitialized()` em tempo de execução.

### 3.2 Correspondência com as especificações do RailApp

Os seis atributos resolvidos por `go-loghub-ident` conectam-se diretamente às
demais especificações em `./specs/`:

| Getter (`lhident`) | Variável de ambiente | Papel normativo no RailApp |
|---|---|---|
| `lhident.MachineID()` | `MACHINE_ID` / `MACHINE_ID_FILE` | Retorna `^[0-9a-f]{32}$` lido por padrão de `/etc/machine-id`, correspondendo ao formato exato do `crid` em `./specs/servers.md`. **Obrigatório:** para serviços que utilizam `crid`, o programa **DEVE** validar diretamente que `/etc/machine-id` existe, não está vazio e contém 32 hex não zerados (não aceitando fallback gerado em `$DATADIR/machine_id` por `go-loghub-ident`). |
| `lhident.AgentUUID()` | `AGENT_UUID` | UUIDv7 canônico persistido em `$DATADIR/agent_uuid`. **DEVE** ser utilizado como o campo `from` de todos os envelopes LogHub originados ou repassados pelo processo (`./specs/kvsync.md` seções 4.1 e 7.1). |
| `lhident.AgentName()` | `AGENT_NAME` | Identificador do serviço/binário (ex.: `railapp-kvsync`, `railapp-netd`), derivado de `AGENT_NAME`, `$DATADIR/agent_name` ou `argv[0]`. |
| `lhident.Hostname()` | `HOSTNAME` | Hostname validado segundo a RFC 1123 (`os.Hostname()` por padrão), compatível com a propriedade `hostname` em `./specs/servers.md`. |
| `lhident.Workspace()` | `WORKSPACE` | Tenant/workspace lógico; nos serviços da malha RailApp **RECOMENDA-SE** definir `WORKSPACE=railapp` (alinhado ao workspace `"railapp"` de `./specs/servers.md`). |
| `lhident.DataDir()` | `DATADIR` | Diretório absoluto de persistência de identidades geradas (`agent_uuid`). |

**Posição geográfica obrigatória (`/etc/gps-location`):** além de
`/etc/machine-id`, todo daemon do RailApp (`railapp-kvsync`, `railapp-netd`,
`railapp-ospf` e `railapp-admin serve`) **DEVE** validar no início de `main()`
que `/etc/gps-location` existe e contém uma posição válida
(`"<latitude>,<longitude>"`, `./specs/servers.md` seção 3.1.1), registrando erro
crítico e encerrando com código diferente de zero em caso de falha. O caminho
**PODE** ser substituído pela variável de ambiente `GPS_LOCATION_FILE` (uso em
testes), análoga a `MACHINE_ID_FILE`.

### 3.3 Isolamento de `DATADIR` por serviço

1. `DATADIR` **DEVE** ser sempre um caminho absoluto previamente criado no
   sistema de arquivos (a biblioteca `go-loghub-ident` não cria `DATADIR` e
   encerra com código `100` se precisar persistir `agent_uuid` em diretório
   inexistente).
2. Como processos que compartilham o mesmo `DATADIR` gravável convergem para o
   mesmo `AgentUUID`, cada daemon distinto do RailApp no mesmo servidor **DEVE**
   utilizar seu próprio subdiretório de estado (ex.:
   `DATADIR=/var/lib/railapp/<servico>`) sempre que precisar de `AgentUUID`
   individual nos envelopes LogHub.
3. Ferramentas CLI efêmeras (ex.: `railappctl`) que apenas consultam APIs locais
   ou validam arquivos `.ini` **PODEM** apontar `DATADIR` para um diretório
   existente de leitura/estado local (ex.: `/var/lib/railapp/cli`) ou receber
   identidade via ambiente.
4. Para depuração de boot, todos os binários herdam automaticamente o suporte a
   `LOGHUB_IDENT_DEBUG=1`, que imprime em `stderr` a fonte exata de cada um dos
   seis campos antes de qualquer saída de erro.

---

## 4. Identificadores temporais com `go-loghub-uuidv7`

Toda geração, análise textual, validação e consulta por intervalo de tempo de
identificadores UUIDv7 no RailApp **DEVE** utilizar a biblioteca
[`github.com/patrickbrandao/go-loghub-uuidv7`](https://github.com/patrickbrandao/go-loghub-uuidv7)
(`import "github.com/patrickbrandao/go-loghub-uuidv7"`).

### 4.1 Regras obrigatórias de uso

1. **Nível 3 (nanossegundos) como padrão de escrita:**
   - Todos os campos `uuid` de manifestos (`./specs/servers.md`,
     `./specs/vlinks.md`, `./specs/tunnels.md`) e todas as versões `uuid` de
     envelopes `kvsync` (`./specs/kvsync.md` seção 3) originados pelos softwares
     RailApp **DEVEM** ser gerados em **`uuidv7.Level3`**:
     `uuidv7.Generate(uuidv7.Level3)` ou `uuidv7.GenerateString(uuidv7.Level3)`.
   - Quando um registro exige simultaneamente o `uuid` e o carimbo `event` do
     envelope LogHub (`uts`, `sub`, `iso` da mesma leitura de relógio, conforme
     `./specs/kvsync.md` seção 4.1), **RECOMENDA-SE** capturar `now := time.Now().UTC()`
     e gerar a versão com `Gen.GenerateAt(uuidv7.Level3, now)` (ou extrair o
     instante do UUID gerado via `TimestampWithLevel(uuidv7.Level3)` /
     `ImportBinary`), garantindo correspondência exata entre `uuid` e `event`.
2. **Gerador compartilhado em serviços concorrentes:**
   - Daemons que geram UUIDs continuamente **DEVEM** instanciar um gerador
     concorrente no boot (`var Gen = uuidv7.NewGenerator()`) e reutilizá-lo
     entre *goroutines*.
3. **Validação estrita na leitura:**
   - Como `uuidv7.FromString` / `Parse` valida apenas a forma textual, todo
     software que recebe UUIDs de arquivos `.ini`, da rede ou de APIs **DEVE**
     verificar também `u.IsValid()` (garantindo versão `7` e variante RFC 9562)
     e normalizar a saída textual para minúsculas (`u.String()`).
4. **Consultas de intervalo temporal:**
   - Varreduras por faixa de tempo em SQLite/PostgreSQL **DEVEM** utilizar
     `uuidv7.MinAt` (e `RangeAt` / `MaxAt` quando aplicável na mesma precisão),
     observando estritamente a regra da seção 8 de `./specs/kvsync.md`
     (`version >= MinAt(from)` e `version < MinAt(to + 1)` em segundos inteiros).
5. **Segurança e entropia:**
   - UUIDs gerados pelo gerador padrão (`NewGenerator`) **NÃO DEVEM** ser usados
     como tokens de autenticação, senhas, chaves secretas de túneis (WireGuard,
     IPsec, MACsec) ou segredos de sessão. Segredos criptográficos **DEVEM**
     usar `crypto/rand` diretamente (ou `uuidv7.NewCryptoGenerator()` quando o
     formato exigido for especificamente um UUIDv7 imprevisível).

---

## 5. Disparo e supervisão pelo `systemd`

Todos os programas residentes ou agendados do RailApp **DEVEM** possuir unidades
do `systemd` instaladas em `/etc/systemd/system/` (ou `/lib/systemd/system/` em
pacotes de distribuição).

### 5.1 Requisitos obrigatórios das unidades `.service`

1. **Tipo e reinício automático:**
   - Usar `Type=simple` (ou `Type=exec` / `Type=notify` quando aplicável);
   - Configurar `Restart=always` (ou `Restart=on-failure` em tarefas sob demanda)
     com `RestartSec=2s`.
2. **Prevenção de *loop* em falhas de identidade (`go-loghub-ident`):**
   - Toda unidade `.service` **DEVE** declarar:
     ```ini
     RestartPreventExitStatus=100 102 103 104 105 106 107 108 109 111 112 113 114
     ```
     Isso impede que o `systemd` reinicie indefinidamente um binário que abortou
     por erro determinístico de configuração/ambiente reportado pelo
     `go-loghub-ident`.
3. **Provisionamento automático de `DATADIR`:**
   - Usar `StateDirectory=railapp/<servico>` no `[Service]` para que o próprio
     `systemd` crie `/var/lib/railapp/<servico>` antes de executar o binário,
     combinado a `Environment="DATADIR=/var/lib/railapp/<servico>"`.
4. **Ambiente padrão e logs:**
   - Definir `Environment="WORKSPACE=railapp"` e `Environment="AGENT_NAME=<nome>"`;
   - Permitir sobrescritas locais opcionais com
     `EnvironmentFile=-/etc/default/railapp-<servico>`;
   - Encaminhar `StandardOutput=journal` e `StandardError=journal` com
     `SyslogIdentifier=railapp-<servico>`.
5. **Permissões de rede:**
   - Serviços que manipulam interfaces Linux, XFRM, rotas ou arquivos protegidos
     em `/etc/railapp/tunnels/` (`0700`/`0600`) executam como `User=root` (ou
     usuário dedicado com `AmbientCapabilities=CAP_NET_ADMIN CAP_NET_RAW` quando
     não precisarem de acesso irrestrito a `root`).

### 5.2 Modelo canônico de unidade `systemd`

Como os serviços do RailApp compartilham `RuntimeDirectory=railapp`, toda
unidade que o declare **DEVE** declarar também `RuntimeDirectoryPreserve=yes`.
Sem isso, o `systemd` apaga `/run/railapp` quando um dos serviços para, o que
remove o estado em uso pelos demais e pode fazer falhar o início simultâneo de
outro (`status=233/RUNTIME_DIRECTORY`). Por `/run` ser `tmpfs`, o diretório
continua sendo descartado no *reboot*.

Exemplo para um serviço `railapp-kvsync.service`:

```ini
[Unit]
Description=RailApp Distributed Key-Value Sync Daemon (kvsync)
Documentation=https://github.com/patrickbrandao/go-loghub-ident
After=network-online.target
Wants=network-online.target
ConditionPathExists=/etc/machine-id

[Service]
Type=simple
User=root
Group=root

StateDirectory=railapp/kvsync
RuntimeDirectory=railapp
RuntimeDirectoryPreserve=yes
ConfigurationDirectory=railapp

Environment="DATADIR=/var/lib/railapp/kvsync"
Environment="WORKSPACE=railapp"
Environment="AGENT_NAME=railapp-kvsync"
EnvironmentFile=-/etc/default/railapp-kvsync

ExecStart=/usr/local/bin/railapp-kvsync
ExecReload=/bin/kill -HUP $MAINPID

Restart=always
RestartSec=2s
RestartPreventExitStatus=100 102 103 104 105 106 107 108 109 111 112 113 114
TimeoutStopSec=15s

StandardOutput=journal
StandardError=journal
SyslogIdentifier=railapp-kvsync

[Install]
WantedBy=multi-user.target
```

---

## 6. Esqueleto mínimo de referência em Go (`main.go`)

```go
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	lhident "github.com/patrickbrandao/go-loghub-ident"
	"github.com/patrickbrandao/go-loghub-uuidv7"
)

var uuidGen = uuidv7.NewGenerator()

func main() {
	// 1. Inicializa a identidade LogHub antes de qualquer goroutine.
	lhident.Initialize()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	now := time.Now().UTC()
	bootEventID := uuidGen.GenerateAt(uuidv7.Level3, now).String()

	fmt.Fprintf(os.Stderr,
		"boot agent=%s agent_uuid=%s machine_id=%s workspace=%s hostname=%s event_uuid=%s\n",
		lhident.AgentName(),
		lhident.AgentUUID(),
		lhident.MachineID(),
		lhident.Workspace(),
		lhident.Hostname(),
		bootEventID,
	)

	<-ctx.Done()
}
```
