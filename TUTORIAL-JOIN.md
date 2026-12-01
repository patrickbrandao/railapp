# Tutorial — Integrando um Novo Servidor na Malha RailApp (`join`)

Este guia descreve o passo a passo para integrar um novo servidor Linux (`amd64`) à rede distribuída **RailApp** junto aos demais servidores do cluster.

---

## 0. Definição de Variáveis

Defina as variáveis abaixo na **sua máquina local** (e reutilize os mesmos valores quando acessar o servidor remoto):

```bash
export NEW_HOST="novo-servidor.example.net"
export NEW_NAME="novo-servidor"
export NEW_ROLE="core"                     # core | edge | satellite
export SSH_PORT="22"
export SEED_ADDR="cloud01.example.net:48100"
```

---

## 1. Pré-requisitos no Novo Servidor (`${NEW_HOST}`)

Conecte-se ao novo servidor:

```bash
ssh -p "${SSH_PORT}" "root@${NEW_HOST}"
```

No servidor remoto, valide e instale as dependências base:

1. **Verifique `/etc/machine-id` (32 caracteres hexadecimais, único — não clonado de outra VM):**
   ```bash
   cat /etc/machine-id
   ```
2. **Grave a posição GPS do servidor em `/etc/gps-location` (obrigatório; formato numérico `latitude,longitude` em graus decimais — sem esse arquivo os serviços RailApp e o `join` recusam a execução):**
   ```bash
   echo "-23.550520,-46.633308" > /etc/gps-location   # substitua pela posição real do servidor
   cat /etc/gps-location
   ```
3. **Instale o FRRouting (`frr`), `chrony` (obrigatório para medição de latência unidirecional do OSPF) e ferramentas WireGuard:**
   ```bash
   apt-get update
   apt-get install -y frr frr-pythontools chrony wireguard-tools
   systemctl enable --now chrony
   ```
   > Não é necessário configurar `/etc/frr/daemons`, `/etc/frr/frr.conf` nem `sysctl` (`ip_forward`, `rp_filter=0`) manualmente — o `railapp-ospf` assume o gerenciamento declarativo desses arquivos e parâmetros automaticamente.
4. **Firewall / portas de rede:**
   - **TCP `48100`** (entrada/saída entre os nós na interface externa) — sincronização `railapp-kvsync`.
   - **UDP para WireGuard** (portas alocadas dinamicamente pelos túneis conforme os `vlinks`) — tráfego dos túneis.
   - **UDP `48101`** (apenas **dentro** das interfaces de túnel) — sondas *ping-pong* 3-way do `railapp-ospf`.
   - **OSPFv2 (IP proto `89`), OSPFv3 e BFD (UDP `3784`/`3785`/`4784`)** — liberados nas interfaces de túnel.

---

## 2. Compilar e Enviar Binários, Assets Web e Unidades `systemd` (Máquina Local)

Na raiz do repositório RailApp na **sua máquina local**, compile os **5 binários** estáticos para `linux/amd64` (ou reutilize os existentes em `bin/` caso já estejam atualizados):

```bash
mkdir -p bin
for app in railapp-kvsync railapp-netd railapp-ospf railapp-admin railappctl; do
  GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -ldflags="-s -w" -o "bin/$app" "./apps/$app"
done
```

Compile também os assets estáticos da interface Web do `railapp-admin` (caso ainda não estejam gerados em `web/railapp-admin/dist/`):

```bash
(cd web/railapp-admin && npm ci && npm run build)
```

Copie os binários (`railapp-kvsync`, `railapp-netd`, `railapp-ospf`, `railapp-admin` e `railappctl`), as **4 unidades `systemd`** e os assets Web para `/usr/share/railapp-admin/` no novo servidor:

```bash
ssh -p "${SSH_PORT}" "root@${NEW_HOST}" "mkdir -p /usr/share/railapp-admin /var/lib/railapp/admin"
scp -P "${SSH_PORT}" bin/railapp* "root@${NEW_HOST}:/usr/local/bin/"
scp -P "${SSH_PORT}" deploy/systemd/railapp-*.service "root@${NEW_HOST}:/etc/systemd/system/"
rsync -az --delete -e "ssh -p ${SSH_PORT}" web/railapp-admin/dist/ "root@${NEW_HOST}:/usr/share/railapp-admin/"
```

---

## 3. Pré-configurar `/etc/railapp/server.ini`

> **Importante:** Antes de executar o `join`, crie `/etc/railapp/server.ini` declarando `role`, `name`, `hostname` e `address` alcançável pelos demais nós. O fluxo `JoinViaSeed` lê esse arquivo como rascunho antes de registrar o servidor no `kvsync`.

No servidor remoto (`${NEW_HOST}`), exporte as mesmas variáveis e crie o manifesto inicial:

```bash
export NEW_HOST="novo-servidor.example.net"
export NEW_NAME="novo-servidor"
export NEW_ROLE="core"
export SEED_ADDR="cloud01.example.net:48100"

mkdir -p /etc/railapp/{servers,vlinks,tunnels}
chmod 700 /etc/railapp/tunnels

cat <<EOF > /etc/railapp/server.ini
status=on
role=${NEW_ROLE}
name=${NEW_NAME}
hostname=${NEW_HOST}
address=${NEW_HOST}:48100
EOF
```

> **Dica:** o campo `address` aceita lista CSV (ex.: `${NEW_HOST}:48100,<IPv4-publico>:48100`). Não preencha `id`, `srvid`, `lo4`, `lo6` nem `uuid` — eles serão atribuídos automaticamente no passo seguinte.

---

## 4. Subir `railapp-kvsync` e Associar o Servidor ao Cluster (*join*)

No servidor remoto (`${NEW_HOST}`):

```bash
systemctl daemon-reload
systemctl enable --now railapp-kvsync.service
```

Execute o *join* apontando para o servidor semente:

```bash
railappctl server join --seed "${SEED_ADDR}"
```

O que acontece automaticamente nesse passo:
- Lê `/etc/machine-id` como `crid` e `/etc/gps-location` como `gps`;
- Sincroniza `servers/*` a partir do servidor semente e seleciona o menor `id` livre (`1`–`999`), derivando `srvid`, `lo4` (`169.254.252.0/22`) e `lo6` (`fd00:169:254:255::/64`);
- Publica `servers/<srvid>` com `role=${NEW_ROLE}` no `kvsync`, aguarda a janela de confirmação de `1,5s` e materializa `/etc/railapp/server.ini` e `/etc/railapp/servers/*.ini`;
- Conecta automaticamente aos demais peers conforme a topologia da `role` (para `core`, *full-mesh* com todos os demais `core`).

Verifique se o inventário e os peers convergiram:

```bash
railappctl status
railappctl peers
```

---

## 5. Descobrir e Publicar os `vlinks` Locais

No servidor remoto (`${NEW_HOST}`), gere automaticamente `/etc/railapp/vlinks/*.ini` a partir das interfaces de rede locais:

```bash
railappctl discover-vlinks
```

Revise os arquivos gerados em `/etc/railapp/vlinks/` (verifique `type`, `network`, `endpoint`, `local` e `gateway`). Caso faça algum ajuste manual em um `.ini`, reinicie o `railapp-kvsync` para republicar no cluster:

```bash
ls -la /etc/railapp/vlinks/
cat /etc/railapp/vlinks/*.ini
```

---

## 6. Planejar e Aplicar os Túneis (*auto-mesh*)

Ainda no servidor remoto (`${NEW_HOST}`) — ou em qualquer nó `core` depois que os `vlinks` sincronizarem:

1. **Simule o plano (dry-run):**
   ```bash
   railappctl mesh plan
   ```
2. **Aplique e publique os novos túneis no `kvsync`:**
   ```bash
   railappctl mesh plan --apply
   ```

Os manifestos simétricos `tunnels/<name>` serão replicados automaticamente para `/etc/railapp/tunnels/` no novo servidor e nos demais nós da malha (onde o `railapp-netd` criará o outro lado de cada túnel).

---

## 7. Ativar `railapp-netd`, `railapp-ospf` e `railapp-admin`

No servidor remoto (`${NEW_HOST}`):

```bash
systemctl enable --now railapp-netd.service
systemctl enable --now railapp-ospf.service
systemctl enable --now railapp-admin.service
```

- `railapp-netd` provisiona `lo4`/`lo6` e todas as interfaces de túnel (`wge-*`, `wgx-*`, etc.).
- `railapp-ospf` configura `/etc/frr/daemons` e `/etc/frr/frr.conf`, inicia/recarrega o `frr.service`, aplica os `sysctl` necessários, inicia as sondas de latência UDP `48101` e sobe OSPFv2/OSPFv3 + BFD.
- `railapp-admin` sobe a API/interface Web de administração na loopback local (`127.0.0.1:48180` e `[::1]:48180`) e na loopback única do servidor (`<lo4>:48180` e `[<lo6>]:48180`), servindo `/usr/share/railapp-admin` (além de disponibilizar a CLI `railapp-admin` para monitoramento, topologia OSPF, eventos `kvsync` e controle remoto).

---

## 8. Verificação Final

Execute no servidor remoto (`${NEW_HOST}`):

```bash
# 1. Validação dos manifestos locais e túneis
railappctl validate

# 2. Saúde dos 4 serviços systemd do RailApp + FRR
systemctl status railapp-kvsync railapp-netd railapp-ospf railapp-admin frr --no-pager

# 3. Interfaces de loopback e túneis WireGuard
ip addr show lo
wg show

# 4. Estado OSPF, latências medidas, vizinhos e rotas instaladas
railappctl ospf status --pretty
railappctl ospf neighbors --pretty
railappctl ospf routes

# 5. Visão global do cluster, topologia OSPF e interface Web (localhost:48180)
railapp-admin overview
railapp-admin topology
railapp-admin topology --matrix
curl -sI http://127.0.0.1:48180/ | head -n 5

# 6. Teste de conectividade até a loopback do fundador (id=1 / cloud01)
ping -c 3 169.254.252.1
ping6 -c 3 fd00:169:254:255::1
```

Para abrir o console Web do `railapp-admin` a partir da sua máquina local (o bind padrão é somente em `127.0.0.1:48180`):

```bash
ssh -p "${SSH_PORT}" -L 48180:127.0.0.1:48180 "root@${NEW_HOST}"
# Acesse http://127.0.0.1:48180 no navegador
```
