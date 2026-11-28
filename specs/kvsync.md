# kvsync — Chaves e valores distribuídos sobre envelope LogHub

> Especificação do protocolo, do armazenamento e da API.
> Versão do documento: **0.4** · Data: 2026-11-28
>
> Este documento não trata da implementação do servidor nem dos clientes.

As palavras **DEVE**, **NÃO DEVE**, **PODE** e **RECOMENDA-SE** têm o sentido
normativo usual: DEVE é obrigatório, PODE é opcional, RECOMENDA-SE é o
caminho preferido salvo motivo contrário.

---

## 1. Objetivo

O kvsync armazena **chaves** com **nome**, **versão (UUIDv7)**, **status** e
**valor JSON**, e as propaga entre servidores, transportadas em **envelope
LogHub**.

- Todo servidor guarda localmente tudo o que aprendeu.
- Uma consulta a uma chave devolve o **último valor aprendido** por aquele
  servidor: o de maior UUIDv7 de versão que ele possui.
- A linha do tempo é dada exclusivamente pelos UUIDv7 de versão.

### 1.1 Fora do escopo

O kvsync **não** resolve, e não tenta resolver:

- **Atraso ou falta de sincronia.** Um servidor que não recebeu a versão mais
  nova trabalha com o valor antigo até recebê-la. Exemplo: se
  `user/joao/password` mudou de `123456` para `123aaa` e o servidor ainda não
  recebeu a mudança, ele não autentica com a senha nova. Rede, energia e
  disponibilidade são responsabilidade de outros sistemas e pessoas.
- **Relógio.** A precisão dos UUIDv7 depende de NTP nos servidores, que é
  responsabilidade do administrador. Um UUIDv7 com data no futuro (por
  exemplo 2099) é aceito como qualquer outro, e cabe ao administrador
  investigar.
- **Escritas concorrentes na mesma chave.** Cada chave tem, por convenção, um
  único sistema que a origina. Se dois sistemas escreverem a mesma chave,
  vence o maior UUIDv7, sem aviso.
- **Travas, transações ou unicidade global.**

---

## 2. Conceitos

| Termo | Definição |
|---|---|
| **Registro** | Uma versão de uma chave: workspace, nome da chave, versão, status e valor. |
| **Chave** | Nome que identifica um objeto dentro de um workspace. |
| **Versão** | UUIDv7 que identifica o registro e o posiciona na linha do tempo. |
| **Valor vigente** | O registro de maior versão que o servidor possui para uma chave. |
| **Workspace** | Espaço isolado de chaves. Workspaces nunca compartilham registros. Padrão: `default`. |
| **Log** | Tudo o que o servidor recebeu, de qualquer época, listável pela ordem da versão. |
| **Tabela de chaves** | O valor vigente de cada chave do workspace. |
| **Servidor** | Uma instância do kvsync com banco próprio (SQLite ou PostgreSQL). |
| **Par** (*peer*) | Outro servidor com o qual este troca registros. |

---

## 3. Versão (UUIDv7)

1. A versão de um registro **DEVE** ser um UUIDv7 (versão 7, variante RFC
   9562).
2. Quem **origina** o registro gera a versão. Ela **NÃO DEVE** ser alterada
   por quem replica.
3. Os servidores e clientes que originam registros **DEVEM** gerar a versão
   em **nível 3** (nanossegundos) com a biblioteca
   [`github.com/patrickbrandao/go-loghub-uuidv7`](https://github.com/patrickbrandao/go-loghub-uuidv7)
   (`uuidv7.Generate(uuidv7.Level3)`), ou com implementação equivalente da
   especificação dessa biblioteca.
4. O **timestamp oficial** do registro é o extraído da versão, e não o
   momento em que o registro chegou.
5. **Ordenação:** a comparação dos 16 bytes da versão (ou da string canônica
   em minúsculas) dá a ordem cronológica. Empates no mesmo nanossegundo são
   resolvidos pelos bits aleatórios. A ordem é a mesma em todos os
   servidores.
6. Um servidor **DEVE** aceitar qualquer UUIDv7 válido, mesmo que não tenha
   sido gerado em nível 3. O nível não pode ser deduzido do UUID.

---

## 4. Envelope LogHub

Todo registro trafega entre servidores, e para o barramento de eventos,
como um envelope LogHub com **exatamente os nove campos** do padrão
(referência: *LogHub JSON envelope (minimal)*). Os campos do envelope seguem
o padrão LogHub sem exceção; todas as propriedades do registro ficam em
`payload`.

### 4.1 Campos do envelope

| Campo | Regra no kvsync |
|---|---|
| `uuid` | A **versão** do registro (UUIDv7 nível 3, minúsculas). |
| `from` | AgentUUID do **software que originou ou está repassando o envelope**. Na origem, é o AgentUUID do originador; a cada repasse **DEVE** ser substituído pelo AgentUUID do servidor que repassa (seção 7.1). |
| `space` | O workspace do LogHub. |
| `type` | `kvsync` ou `kvsync.<sufixo>` (ex.: `kvsync.log`, `kvsync.user`, `kvsync.server.links`). |
| `level` | Sempre `9` (data). |
| `sid` | Definido por quem origina. Mantido nos repasses. `0` se não houver. |
| `step` | `0` na origem. Cada repasse soma 1. |
| `event` | Instante do fato (`uts`, `sub`, `iso`), da mesma leitura de relógio que gerou o `uuid`. Mantido nos repasses. Não participa da sincronização. |
| `payload` | O registro (seção 4.2). |

Regras de formato:

- `space` segue o padrão LogHub: `^[a-z0-9.-]+$`, de 1 a 64 caracteres, sem
  segmentos vazios (`a..b`).
- `type`: `^kvsync(\.[a-z0-9_-]+)*$`, até 64 caracteres, sem segmentos
  vazios.

### 4.2 `payload`

```json
{
  "workspace": "default",
  "key": "user/joao/password",
  "status": 1,
  "value": { }
}
```

| Campo | Tipo | Regra |
|---|---|---|
| `workspace` | string | Workspace da chave (`^[a-z0-9.-]+$`, 1 a 64 caracteres, sem segmentos vazios `..`). **DEVE** ser idêntico ao campo `space` do envelope. |
| `key` | string | UTF-8, de 1 a 255 bytes, sem caracteres de controle (U+0000–U+001F e U+007F). |
| `status` | inteiro ≥ 0 | `0` = deletado; `1` = ativo; `2` ou mais = ativos especiais, com significado definido pela aplicação. |
| `value` | objeto JSON | Vazio (`{}`) ou com qualquer conteúdo. O padrão não interpreta o valor, uso livre. |

Informações de negócio, como origem, dono ou motivo, vão dentro de `value`.

### 4.3 Exemplos

Registro ativo, na origem:

```json
{
  "uuid": "019e9ace-a992-79d2-9460-e33944a68428",
  "from": "019bc119-0100-7266-97fb-d735facdf2d2",
  "space": "default",
  "type": "kvsync.user",
  "level": 9,
  "sid": 0,
  "step": 0,
  "event": { "uts": 1792371600, "sub": 123456789, "iso": "2026-10-19T05:00:00.123Z" },
  "payload": {
    "workspace": "default",
    "key": "user/joao/password",
    "status": 1,
    "value": { "hash": "$argon2id$v=19$..." }
  }
}
```

Deleção, que é uma nova versão com status `0`:

```json
{
  "uuid": "019e9b10-0000-7000-8000-4f2a1c9d0e11",
  "from": "019bc119-0100-7266-97fb-d735facdf2d2",
  "space": "default",
  "type": "kvsync.user",
  "level": 9,
  "sid": 0,
  "step": 0,
  "event": { "uts": 1792375200, "sub": 0, "iso": "2026-10-19T06:00:00.000Z" },
  "payload": { "workspace": "default", "key": "user/joao/password", "status": 0, "value": {} }
}
```

---

## 5. Armazenamento

Na versão **v1**, o servidor **DEVE** utilizar **SQLite em Go puro**
(`modernc.org/sqlite`, compatível com `CGO_ENABLED=0` conforme
`./specs/go-standard.md`). Suporte a **PostgreSQL** é opcional e adiado para
versão futura (mantendo-se o esquema SQL compatível com ambos). Cada workspace
tem suas próprias tabelas, porque os workspaces nunca se misturam.

### 5.1 Tabelas por workspace

**Log**: tudo o que chegou, de qualquer época, na ordem de chegada; consultado
pela ordem da versão.

| Coluna | Tipo | Observação |
|---|---|---|
| `version` | UUID | Chave primária. |
| `key` | texto | Indexado. |
| `status` | inteiro | |
| `envelope` | JSON | O envelope como recebido. |
| `received_at` | inteiro | Segundos Unix UTC da chegada. |

**Chaves**: o valor vigente.

| Coluna | Tipo | Observação |
|---|---|---|
| `key` | texto | Chave primária. |
| `last_version` | UUID | Maior versão conhecida da chave. |
| `status` | inteiro | Status do `last_version`. |
| `envelope` | JSON | Envelope completo `last_version`. |

O envelope é guardado porque o repasse (seção 7) **DEVE** manter `uuid`,
`event`, `space`, `type`, `level` e `sid`, e trocar apenas `from` e `step`.

### 5.2 Tabelas globais do servidor

**Workspaces**: `id`, `name` (único), `created_at`.

> Nomes de workspace contêm `.` e `-`, e o PostgreSQL limita identificadores
> a 63 bytes. RECOMENDA-SE nomear as tabelas pelo `id` numérico
> (`kv_<id>_log`, `kv_<id>_keys`).

**Pares** (*peers*): servidores que este consulta e com os quais troca
registros.

| Coluna | Observação |
|---|---|
| `name` | Nome livre para identificação. |
| `scheme` | `http` ou `https`. |
| `host` | Nome ou IP. |
| `port` | Padrão `80` para `http` e `443` para `https`. |
| `token` | Opcional (seção 11). |
| `enabled` | Liga ou desliga o par. |
| `workspaces` | Lista de workspaces assinados nesse par; `*` para todos. |

### 5.3 Timestamp base

- Cada servidor tem uma configuração `base_timestamp` (segundos Unix UTC,
  padrão `0`).
- Registros cuja versão tenha timestamp **menor** que `base_timestamp` são
  recusados.
- O servidor **PODE** permitir um `base_timestamp` diferente por workspace.
- Alterar o `base_timestamp` não apaga dados. A limpeza do log abaixo da base
  é uma operação administrativa opcional, que **NÃO DEVE** remover o valor
  vigente de nenhuma chave.

---

## 6. Regras de recebimento

Ao receber um envelope, seja de um par, da API ou do barramento, o servidor
**DEVE**, nesta ordem:

1. **Recusar** quando:
   - o envelope não for LogHub válido (nove campos com as regras do padrão);
   - `type` não for `kvsync` ou `kvsync.*`;
   - `level` for diferente de `9`;
   - `uuid` não for um UUIDv7 válido;
   - o `payload` for inválido (seção 4.2);
   - `payload.workspace` for diferente de `space`.
2. **Recusar** se `step ≥ 32`.
3. **Recusar** se o timestamp da versão for menor que o `base_timestamp`.
4. **Criar o workspace** se ele não existir. A implementação **PODE**
   bloquear ou personalizar essa criação automática.
5. **Ignorar**, sem gravar e sem repassar, se a versão (`uuid`) já existe no
   log. A deduplicação é **somente pelo `uuid`**, e não por `(uuid, step)`.
6. **Gravar no log.**
7. **Atualizar a tabela de chaves** se a chave não existe ou se
   `version > last_version`. Uma versão mais antiga que a vigente fica só no
   log.
8. **Repassar** (seção 7).

Consequências:

- Um servidor pode ter buracos no log, por registros que ainda não chegaram.
  A ordem pela versão continua correta.
- Todos os servidores que recebem o mesmo conjunto de registros chegam ao
  mesmo valor vigente para cada chave, em qualquer ordem de chegada.

---

## 7. Propagação

### 7.1 Repasse (broadcast)

- Todo registro **gravado pela primeira vez** (passo 6 da seção 6) **DEVE**
  ser repassado a todos os pares conectados que assinam aquele workspace,
  **exceto** a conexão de onde ele veio.
- O repasse **DEVE** manter `uuid`, `space`, `type`, `level`, `sid`, `event`
  e `payload`, e trocar:
  - `step` → `step` recebido + 1;
  - `from` → AgentUUID do servidor que repassa.
- Se o novo `step` chegar a 32, o envelope **NÃO DEVE** ser repassado.
- Um registro já existente não é repassado. Isso encerra qualquer ciclo,
  em qualquer topologia.

### 7.2 Registros originados localmente

Um registro criado pela API local nasce com `step = 0` e `from` igual ao
AgentUUID do servidor. Ele **DEVE** passar pelas mesmas validações de formato e
`base_timestamp` (passos 1 a 4 da seção 6) antes de ser gravado e propagado
(passos 6 a 8 da seção 6).

### 7.3 Topologia

- O mesmo binário atua como servidor (aceita conexões) e como cliente
  (conecta nos pares cadastrados). Após o handshake, a conexão é simétrica:
  os dois lados enviam e recebem registros.
- RECOMENDA-SE um núcleo de servidores sólidos em malha entre si, com os
  demais conectados a um ou mais servidores do núcleo. Malha completa entre
  todos é escolha, e custo, de quem a configurar.
- O registro não sabe por quantos caminhos passou. A deduplicação por `uuid`
  garante uma única gravação por servidor.

---

## 8. Tempo nas consultas

- Todo timestamp de consulta é **Unix em segundos, UTC**.
- Um timestamp `T` cobre o segundo inteiro: de `T.000000000` a
  `T.999999999`.
- **Parâmetros:**
  - `from`: início; omitido = `0` (1970-01-01).
  - `to`: fim; omitido = **sem limite superior** (inclui versões com data
    futura).
  - `last`: os últimos N segundos até agora; substitui `from` e `to`.
- **Durações** (`last`): número puro em segundos, ou combinação de número e
  unidade.
  - Formato: `^([0-9]+[smhdw])+$` ou `^[0-9]+$`.
  - Unidades: `s` = 1, `m` = 60, `h` = 3600, `d` = 86400, `w` = 604800.
  - Exemplos: `90`, `30m`, `6h`, `1d`, `1d12h`, `2w`.
- **Intervalo efetivo sobre as versões:**
  `version >= MinAt(from)` e `version < MinAt(to + 1)`.
  - `MinAt` é a função da biblioteca `go-loghub-uuidv7`.
  - Em segundos inteiros, esses limites valem para UUIDv7 de **qualquer**
    nível.
  - Não use `MaxAt(Level3, to + 999999999 ns)` como limite superior: ele
    exclui UUIDs de nível 1 gerados no último milissegundo do segundo.

---

## 9. Hash (consulta)

O hash serve **apenas** para consulta: um cliente pode usá-lo para conferir
se tem os mesmos registros que outro servidor. Nenhuma regra de propagação
depende dele.

```
hash = SHA-256( concat( "<version> <key>\n" ) )   para cada registro, em ordem crescente de version
```

- `version` no formato canônico de 36 caracteres, em minúsculas.
- `key` em UTF-8, como está no registro.
- Resultado em hexadecimal minúsculo.
- Conjunto vazio: SHA-256 da string vazia
  (`e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855`).

Variações:

- **Faixa:** registros do log no intervalo de tempo (seção 8).
- **Workspace:** o log inteiro (`from=0`, sem `to`).
- **Chave:** todas as versões de uma chave presentes no log.

O hash é calculado sob demanda. Como cada servidor pode ter buracos e limpar
seu log, hashes diferentes indicam apenas que os conjuntos diferem.

---

## 10. API sugerida

HTTP com JSON. Todas as rotas ficam sob `/v1`.

- `{ws}` é o nome do workspace.
- `{key…}` é o nome da chave codificado em URL; pode conter `/`.

### 10.1 Resumo

| Método | Rota | Função |
|---|---|---|
| GET | `/v1/ws` | Lista os workspaces com suas informações. |
| GET | `/v1/ws/{ws}` | Informações de um workspace. |
| GET | `/v1/ws/{ws}/keys` | Lista as chaves com o valor vigente, completa ou paginada. |
| GET | `/v1/ws/{ws}/keys/{key…}` | Valor vigente de uma chave. |
| PUT | `/v1/ws/{ws}/keys/{key…}` | Cria uma nova versão da chave. |
| DELETE | `/v1/ws/{ws}/keys/{key…}` | Cria uma nova versão com status `0`. |
| GET | `/v1/ws/{ws}/versions/{key…}` | Versões de uma chave presentes no log, com o hash da chave. |
| GET | `/v1/ws/{ws}/log` | Registros do log por faixa de tempo, em ordem de versão. |
| POST | `/v1/ws/{ws}/log` | Envio de envelopes em lote. |
| GET | `/v1/ws/{ws}/hash` | Hash de uma faixa de tempo do log. |
| GET | `/v1/peers` | Lista os pares cadastrados na tabela global de pares. |
| PUT | `/v1/peers/{name}` | Cadastra ou atualiza um par (`scheme`, `host`, `port`, `token`, `enabled`, `workspaces`). |
| DELETE | `/v1/peers/{name}` | Remove um par e encerra sua conexão ativa. |
| GET | `/v1/stream` | Conexão WebSocket para troca de registros em tempo real. |

> As versões de uma chave ficam em `/versions/{key…}`, e não em
> `/keys/{key…}/versions`, para não confundir uma chave terminada em
> `/versions` com a rota.

### 10.2 Workspaces

`GET /v1/ws/{ws}`

```json
{
  "workspace": "default",
  "keys": 15230,
  "keys_active": 14987,
  "log_count": 48211,
  "last_version": "019e9b10-0000-7000-8000-4f2a1c9d0e11",
  "last_received": { "version": "019e2a00-1111-7222-8333-444455556666", "received_at": 1792375230 },
  "base_timestamp": 0
}
```

- `last_version`: o maior UUIDv7 do log, isto é, o registro mais novo na
  linha do tempo (`null` quando `log_count == 0`).
- `last_received`: o último registro que chegou a este servidor, que pode ser
  antigo (`null` quando `log_count == 0`).

`GET /v1/ws` devolve `{ "items": [ <o mesmo objeto acima>, ... ] }`.

### 10.3 Chaves

`GET /v1/ws/{ws}/keys`

| Parâmetro | Padrão | Função |
|---|---|---|
| `prefix` | | Só chaves que começam com o prefixo. |
| `deleted` | `0` | `1` inclui chaves com status `0`. |
| `status` | | Filtra por um status exato. |
| `order` | `key` | `key` (alfabética) ou `version` (pela `last_version`). |
| `desc` | `0` | `1` inverte a ordem; com `order=version`, as mais recentes primeiro. |
| `after` | | Cursor: a última chave (`order=key`) ou versão (`order=version`) da página anterior. Filtra `> after` quando `desc=0` e `< after` quando `desc=1`. |
| `limit` | `1000` | Tamanho da página. `0` = lista completa até o teto configurável do servidor (padrão `10000`). |
| `envelope` | `1` | `0` devolve só `key`, `version` e `status`. |

```json
{
  "items": [
    { "key": "user/joao/password", "version": "019e9ace-…", "status": 1, "envelope": { } }
  ],
  "next": "user/joao/password"
}
```

`next` é `null` na última página.

`GET /v1/ws/{ws}/keys/{key…}`

- Devolve o envelope vigente.
- Devolve `404` se a chave não existe ou se o status vigente é `0`.
- Com `?deleted=1`, devolve também a chave deletada.

`PUT /v1/ws/{ws}/keys/{key…}`: o servidor monta o envelope (seção 4) com
`uuid` nível 3, `event` da mesma leitura de relógio, `step = 0`, `from` igual
ao próprio AgentUUID e `level = 9`.

```json
{ "status": 1, "value": { }, "type": "kvsync.user", "sid": 0 }
```

- `status` padrão `1`, `type` padrão `kvsync`, `sid` padrão `0`.
- Resposta: `{ "version": "<uuid>", "result": "inserted" }`.

`DELETE /v1/ws/{ws}/keys/{key…}`: equivale a `PUT` com `status: 0` e
`value: {}`.

### 10.4 Versões de uma chave

`GET /v1/ws/{ws}/versions/{key…}?after=&limit=&envelope=0|1`

```json
{
  "key": "user/joao/password",
  "count": 2,
  "hash": "9f2c…",
  "items": [
    { "version": "019e2a00-…", "status": 1 },
    { "version": "019e9ace-…", "status": 1 }
  ],
  "next": null
}
```

`count` e `hash` consideram todas as versões da chave presentes no log, e não
só a página.

### 10.5 Log

`GET /v1/ws/{ws}/log`

| Parâmetro | Padrão | Função |
|---|---|---|
| `from`, `to`, `last` | | Faixa de tempo (seção 8). |
| `key` | | Só versões de uma chave. |
| `desc` | `0` | `1` = mais recentes primeiro. |
| `after` | | Cursor: a última versão da página anterior. |
| `limit` | `1000` | Tamanho da página. |
| `envelope` | `1` | `0` devolve só `version`, `key`, `status` e `received_at`. |

Resposta: `{ "items": [ ... ], "next": "<uuid>" | null }`.

`POST /v1/ws/{ws}/log`: recebe um lote de envelopes (máximo **500** envelopes
por requisição), cada um processado pelas regras da seção 6. Se qualquer
envelope possuir `space != {ws}` ou `payload.workspace != {ws}`, o item **DEVE**
ser recusado com `result: "invalid"` e `reason: "workspace_mismatch"`.

```json
{ "envelopes": [ { }, { } ] }
```

Resposta, na mesma ordem do lote:

```json
{
  "results": [
    { "uuid": "019e…", "result": "inserted" },
    { "uuid": "019e…", "result": "exists" },
    { "uuid": "019e…", "result": "refused", "reason": "below_base_timestamp" },
    { "uuid": null,    "result": "invalid", "reason": "payload.key missing" }
  ]
}
```

Valores de `result`: `inserted`, `exists`, `refused`, `invalid`.

### 10.6 Hash

`GET /v1/ws/{ws}/hash?from=&to=` ou `?last=`

```json
{
  "from": 1792281600,
  "to": 1792367999,
  "count": 1240,
  "hash": "5b1d…",
  "min_version": "019e5600-…",
  "max_version": "019e9a7f-…"
}
```

- `to` é `null` quando a faixa não tem limite superior.
- `min_version` e `max_version` são `null` quando `count = 0`.

### 10.7 Erros

Erros usam o status HTTP adequado e o corpo:

```json
{ "error": "invalid_workspace", "message": "..." }
```

### 10.8 Pares (`/v1/peers`)

- `GET /v1/peers` devolve `{ "items": [ { "name": "...", "scheme": "http", "host": "...", "port": 48100, "enabled": true, "workspaces": ["*"] } ] }` (o campo `token` não é exposto na listagem).
- `PUT /v1/peers/{name}` cria ou atualiza o par `{name}` com corpo JSON `{ "scheme": "http", "host": "...", "port": 48100, "token": "", "enabled": true, "workspaces": ["*"] }` (padrões: `scheme="http"`, `port=48100`, `enabled=true`, `workspaces=["*"]`).
- `DELETE /v1/peers/{name}` remove o par e encerra sua conexão WebSocket ativa.

### 10.9 Stream (WebSocket)

`GET /v1/stream` com *upgrade* para WebSocket. Todas as mensagens são objetos
JSON planos contendo o campo discriminador `op` na raiz:

| `op` | Sentido | Esquema JSON na raiz |
|---|---|---|
| `hello` | quem conecta → quem aceita | `{ "op": "hello", "from": "<AgentUUID>", "token": "", "workspaces": ["*"] }` |
| `welcome` | quem aceita → quem conecta | `{ "op": "welcome", "from": "<AgentUUID>", "workspaces": ["*"] }` |
| `record` | ambos | `{ "op": "record", "envelope": { ... } }` |
| `records` | ambos | `{ "op": "records", "envelopes": [ { ... } ] }` |
| `result` | ambos (opcional) | `{ "op": "result", "uuid": "<uuid>", "result": "refused\|invalid", "reason": "..." }` |
| `error` | ambos | `{ "op": "error", "error": "...", "message": "..." }`; em seguida a conexão é fechada |

- A primeira mensagem após o *upgrade* **DEVE** ser `hello` (timeout padrão: `10s`);
  se o primeiro frame não for `hello` válido, o servidor envia `error` e fecha a conexão.
- **Deduplicação de conexões por par:** caso já exista uma sessão WebSocket ativa
  com o mesmo `from` (`AgentUUID`) remoto, o servidor **DEVE** encerrar a conexão
  anterior e manter apenas a mais recente (ou rejeitar a duplicata conforme regra
  de `./specs/kvmesh.md`), evitando duplicação de *broadcast*.
- Após o `welcome`, cada lado envia ao outro os registros que repassa (seção
  7.1) dos workspaces assinados.
- Todo envelope recebido pelo stream segue as regras da seção 6.
- A manutenção da conexão usa os frames de *ping/pong* do próprio WebSocket.

---

## 11. Segurança (opcional — fora do escopo crítico da fase v1)

Todos os mecanismos abaixo são independentes e opcionais. O servidor **DEVE**
funcionar em modo aberto (`http`/`ws` sem token) na fase inicial de implantação,
priorizando convergência e estabilidade funcional; o endurecimento criptográfico
do transporte `kvsync`/`kvmesh` fica reservado para fase futura.

- **TLS:** `https`/`wss` com certificado e chave configurados (opcional).
- **Token:** `Authorization: Bearer <token>` nas rotas HTTP e campo `token`
  no `hello` do stream. O token de cada par fica na tabela de pares (opcional).
- **API local:** pode escutar em `0.0.0.0:48100` / `[::]:48100` (padrão) ou
  restringir-se a `127.0.0.1` / socket Unix conforme `LISTEN_ADDR`.

---

## 12. Barramento de eventos (opcional)

O servidor **PODE** publicar envelopes em Redis/Valkey e em NATS.

- O que se publica é sempre o **envelope LogHub**.
- `step`:
  - quem origina o registro publica com `step = 0`;
  - quem processa um registro recebido publica com `step` recebido + 1 e
    `from` igual à própria identidade.
- **Assunto/canal:** `loghub.{space}.{type}`, o padrão LogHub.
- **Redis/Valkey:** `PUBLISH` (difusão) e, opcionalmente, `XADD` (Streams,
  para fila).
- **NATS:** publicação comum, ou JetStream quando houver stream configurado
  para o assunto.
- **O que publicar** (somente novidades, valores vigentes, registros antigos,
  sincronizações etc.) é decisão do software e de quem participa. O padrão
  não impõe regra.

---

## 13. Comportamento padrão de um cliente

RECOMENDA-SE que um cliente, ao conectar a um par:

1. abra o stream (seção 10.8) para receber as novidades;
2. baixe a lista de **todas as chaves com seus últimos valores**
   (`GET /v1/ws/{ws}/keys?deleted=1`), completa ou paginada, à escolha do
   cliente. `deleted=1` é necessário para aprender também as deleções;
3. envie cada envelope recebido pelas regras da seção 6. Eles atualizam a
   tabela de chaves local somente quando a versão é maior.

Sincronizar o passado (log), conferir hashes e enviar registros ao par são
técnicas que cada cliente **PODE** usar com as rotas da seção 10.

---

## 14. Ideias avaliadas e descartadas nesta versão

| Ideia | Motivo do descarte |
|---|---|
| Relógio híbrido (HLC), controle de diferença de relógio, quarentena de UUIDs no futuro | Relógio é responsabilidade do NTP e do administrador. |
| `first_version` por chave | Substituído pelo `base_timestamp` do servidor (seção 5.3). |
| Sequência local (`seq`) no log e feed de mudanças por cursor | O log é consultado pela ordem da versão. O cliente decide a técnica de sincronização. |
| Hash incremental (XOR) materializado por hora, hash consolidado da tabela de chaves | Complexidade sem necessidade. O hash é só consulta, calculado sob demanda (seção 9). |
| Replicar o envelope sem alterar `step` e `from` | Viola a regra de encaminhamento do LogHub. |
| Campo `origin` no `payload` | Origem é informação de negócio e vai em `value`. |

---

## 15. Limites operacionais e padrões normativos (v1)

| Parâmetro | Valor padrão / Regra v1 |
|---|---|
| **Porta padrão de escuta** | `48100` (`LISTEN_ADDR=:48100`, configurável por env ou flag `-listen`) |
| **Tamanho máximo do envelope JSON** | `262144` bytes (`256 KiB`) |
| **Tamanho máximo de lote em `POST /log` e `records`** | `500` envelopes por requisição/frame |
| **Teto de `limit=0` em `GET /keys`** | Configurável; padrão `10000` registros por resposta |
| **Precisão de `received_at`** | Inteiro Unix em segundos UTC (`int64`) |
| **Persistência v1** | SQLite em Go puro (`modernc.org/sqlite`) em `$DATADIR/kvsync.db` |
| **Transporte v1** | HTTP/WS aberto por padrão; TLS e token opcionais (fechamento criptográfico previsto para fase futura) |

