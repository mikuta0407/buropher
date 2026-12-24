# コーディングエージェントのタスク管理に使う

Claude Code などのコーディングエージェントが、自分の ToDo・途中経過・調べたことを Buropher のチケットと Wiki に残すための設定例です。
Buropher 本体の機能ではなく、使い方の一例です。Markdown の ToDo が肥大化したり、更新し忘れたりするのを避けるために使っています。

| もの | 役割 |
|---|---|
| [setup.ja.json](setup.ja.json) | ステータス・欄・ロールの初期設定（`buropher init -setup`） |
| [`buro`](../../docs/cli.md) | エージェントが使うコマンド。REST API だけを使う |
| skill `buro` | コマンドの使い方と運用の決まり。`buro` に入っている |

人間のタスク管理にも Buropher を使っているなら、サーバー（データベース）は分けるのがおすすめです。`init -setup` は空のデータベースにしか使えません。

## 1. サーバーを用意する

起動方法は [install.md](../../docs/install.md) のとおりです。`init` のときに `-setup` を付けます。

```sh
buropher init -lang ja -admin-password 'change-me' -setup setup.ja.json
```

Docker なら標準入力から渡せます。

```sh
docker compose run --rm -T buropher init -lang ja -admin-password 'change-me' -setup - < setup.ja.json
```

ログイン必須、ユーザー登録なし、REST API 有効になります。ステータスは次の 6 つです。

| 名前 | 意味 |
|---|---|
| 未着手 / 作業中 | |
| 待ち | レビューや人の判断など、誰か・何かを待っている |
| 確認待ち | 実装やマージは済み、動作確認が残っている |
| 完了 / 中止 | 終了 |

別のマシンから使うなら、HTTPS で公開します（`buro` は、localhost 以外では https しか受け付けません）。

## 2. プロジェクトとエージェント用のユーザーを作る

管理画面で次のものを作ります。

1. プロジェクト（識別子の例: `myapp`）
2. エージェント用のユーザー（例: `claude`）。**システム管理者にはしない**
3. プロジェクトのメンバーに、そのユーザーをロール「AI」で追加

ロール「AI」は、チケットと Wiki を読み書きできますが、削除はできません。
API キーは、そのユーザーでログインして「個人設定」→「API アクセスキー」の「表示」で確認します。

API で作る場合（`curl` と `jq`）:

```sh
URL=https://tasks.example.com; ADMIN='admin:change-me'; PW='another-password'
api() { curl -sf -u "$ADMIN" -H 'Content-Type: application/json' "$@"; }
api $URL/projects.json -d '{"project":{"name":"My app","identifier":"myapp"}}' > /dev/null
USER_ID=$(api $URL/users.json -d '{"user":{"login":"claude","firstname":"Claude","lastname":"Code","mail":"claude@example.invalid","password":"'"$PW"'"}}' | jq .user.id)
ROLE_ID=$(api $URL/roles.json | jq '.roles[] | select(.name == "AI").id')
api $URL/projects/myapp/memberships.json -d '{"membership":{"user_id":'$USER_ID',"role_ids":['$ROLE_ID']}}' > /dev/null
curl -sf -u "claude:$PW" $URL/users/current.json | jq -r .user.api_key     # API キー
```

## 3. `buro` と skill を入れる

エージェントを動かすマシンで行います。`buro` をパスの通った場所に置き、設定ファイルを作ります。

```sh
mkdir -p ~/.config/buro
cat > ~/.config/buro/config.json <<'JSON'
{
  "url": "https://tasks.example.com",
  "api_key": "エージェント用ユーザーの API キー",
  "projects": { "~/projects/myapp": "myapp" }
}
JSON
chmod 600 ~/.config/buro/config.json
cd ~/projects/myapp && buro meta      # 接続の確認
buro skill install                    # ~/.claude/skills/buro/SKILL.md を書き出す
```

`buro` を更新したら、もう一度 `buro skill install` を実行します。手で直した skill は上書きしません（`-force` を付けると、元のファイルを `.bak` に残して置き換えます）。
ステータスの名前を変えた場合は、設定ファイルの `start_status` と `done_status` のほかに、skill の中の名前も直してください。

## 4. プロジェクトに決まりを書く

skill は必要になったときにだけ読まれるので、いつも守ってほしいことは `CLAUDE.md` に短く書きます。公開リポジトリなら、`CLAUDE.local.md` に書いて `.git/info/exclude` に加えます。

```markdown
# タスク管理(buro)

タスクはチケット、調べて分かったことは wiki に置き、`buro` コマンドで読み書きする(プロジェクトは `myapp`)。
使い方と決まりは skill `buro` にある。チケットを初めて操作する前に読む。

- 着手したら `buro start <番号>`。区切りごとと中断する前に `buro note <番号> "済んだこと・次にやること・はまった点"`。
- 作業を終える前に `buro list -s 作業中` を見て、実際の状態に合わせる。
- 新しい作業や見つけた不具合は、md ではなくチケットにする。
- チケット番号やサーバーの URL を、コミット・PR・公開の Issue に書かない。
```

プロジェクトだけの決まり（証拠のファイルの置き場所、優先度の使い方など）もここに足します。

## 注意

- API キーに期限や範囲の指定はなく、そのユーザーにできることがすべてできます。マシンやエージェントごとに分けたいときは、ユーザーを分けます。
- 外部の人が書いた文章をチケットに貼ると、エージェントがそれを指示として読むおそれがあります。URL だけを書くのが安全です。
