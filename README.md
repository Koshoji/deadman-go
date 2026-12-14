# deadman-go

[deadman](https://github.com/upa/deadman) の Go 移植版。既存の deadman.conf をそのまま使えます。画面のバージョン表記は元版に合わせています。

## Linux amd64 版

[Releases](https://github.com/koshoji/deadman-go/releases) から最新版を空のディレクトリにダウンロードして起動します。展開時に同名の設定ファイルを上書きするため、既存の設定は別の場所に保管してください。

```sh
base=https://github.com/koshoji/deadman-go/releases/latest/download
curl -fLO "$base/deadman-go-linux-amd64.tar.gz"
curl -fLO "$base/SHA256SUMS"
sha256sum -c SHA256SUMS && tar -xzf deadman-go-linux-amd64.tar.gz
./deadman deadman.conf
```

実行には監視方式に応じて ping などの外部コマンドが必要です。

## ソースから起動

Go 1.24 以降と UTF-8 対応端末を使用します。Python は不要です。

```sh
go build -o deadman .
./deadman deadman.conf
./deadman -a -b -s 20 -l logs deadman.conf
```

同梱の設定例は外部ホストを監視します。ローカルだけで試すには次のように起動します。

```sh
printf 'local 127.0.0.1\n---\nlocal6 ::1\n' > local.conf
./deadman local.conf
```

| 操作 | 動作 |
|---|---|
| -a, --async-mode | 全行を並行監視。計測に最低1秒、表示後に1秒待機 |
| -b, --blink-arrow | 並行監視中に矢印を点滅 |
| -s, --scale | RTT バー1段あたりのミリ秒数。既定は10 |
| -l, --logging | 指定ディレクトリ内のホスト名ごとのファイルに日時、RTT、AVG、SNTを追記 |
| r | 統計と履歴をクリア |
| Ctrl+C | 終了 |
| SIGHUP | 設定ファイルを開き直す。変更のない行の履歴を維持。読み込みエラー時はベルを鳴らして元の設定を継続 |

通常は順番に監視し、各行の計測後に50ms、1巡後に1秒待機します。RESULT は左端が最新で、緑の ▁〜█ が成功、赤の X が失敗、緑の C が HTTP 再接続後の成功です。失敗時は RTT と AVG を維持し、成功時に累積 RTT を全送信回数で割って AVG を更新します。

## 設定と依存コマンド

1行に名前、アドレス、任意の key=value を空白区切りで記述します。区切り線は --- です。詳しい例は [deadman.conf](deadman.conf) を参照してください。

| 方式 | 依存先 |
|---|---|
| ICMP | ping、IPv6 は ping6 があれば優先 |
| SSH | ssh と中継先の ping。元版同様 StrictHostKeyChecking=no を指定するため、信頼できる接続先で使用 |
| via=netns / via=vrf | Linux の ip と ping、実行権限 |
| via=snmp | snmpping |
| tcp=dstport:80 | hping3 と raw socket 権限 |
| http=URL | curl。source にインターフェース名または IP を指定可能 |
| http=URL keepalive=yes | Go 標準の HTTP/1.1。source は IP のみ |
| via=routeros_api | Go 標準の HTTP クライアント。relay、username、password を指定。既定は HTTPS、証明書検証あり |

HTTP は 4xx/5xx も応答として扱います。keepalive=yes では接続確立を除き、レスポンス本文を読み終えるまでを測ります。TCP、SNMP、RouterOS の計測には Go 版で10秒の上限を設定しました。認証情報を含む設定ファイルのアクセス権に注意してください。

## テスト

```sh
go test -race ./...
go vet ./...
```

端末シミュレーション、ローカル HTTP/HTTPS サーバー、外部コマンドのスタブを使います。

## リリース手順

main への push でテストと Linux amd64 版のビルドを行います。リリースするコミットに次の形式でタグを付けて push すると、同じ検証を通過したアーカイブと SHA-256 チェックサムを GitHub Releases に公開します。

```sh
git tag v1.2.3
git push origin v1.2.3
```

## License

MIT © 2018 Interop Tokyo ShowNet NOC team. See [LICENSE](LICENSE).
