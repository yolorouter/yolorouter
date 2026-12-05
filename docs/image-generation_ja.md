# 画像生成

[English](image-generation.md) · [中文版](image-generation_zh.md) · 日本語

`POST /v1/images/generations` と `POST /v1/images/edits` は、コンソールで出力
モダリティが**画像**と宣言されたモデルを提供します。リクエストとレスポンスは
OpenAI Images API 形状のため、OpenAI SDK が無改造で動きます:

```bash
curl https://your-router/v1/images/generations \
  -H "Authorization: Bearer sk-yours" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "my-image-model",
    "prompt": "a red fox in the snow",
    "n": 1,
    "size": "1024x1024"
  }'
```

```json
{
  "created": 1700000000,
  "data": [{ "url": "https://upstream.example/img.png" }]
}
```

## 何が転送されるか

リクエストボディは `model` フィールドだけがプロバイダー自身のモデル ID に書き
換えられて転送されます。このゲートウェイが読まないフィールド（`style`、
`background`、プロバイダー私有の拡張……）は、書いたままの形で上流に届きます。

## 上流方言

- **OpenAI 互換プロバイダー**はそのまま透過されます。
- **DashScope プロバイダー**（ベース URL が `dashscope.aliyuncs.com`、
  `dashscope-intl.aliyuncs.com`、または Model Studio ワークスペースドメイン
  `{workspaceId}.{region}.maas.aliyuncs.com`）はネイティブのマルチモーダル生成
  エンドポイント経由で応答します: リクエストはその方言の形状に再エンコードされ
  （サイズ区切り `1024x1024` は `1024*1024` に）、レスポンスは OpenAI 形状に
  デコードされます。DashScope は**URL のみ**で応答します——
  `response_format: "b64_json"` リクエストは、その理由を試行行に記録したうえで
  それらの候補では拒否されます。
- **Kling プロバイダー**（ベース URL が `*.klingai.com`）は新設計の画像タスク
  エンドポイント経由で応答します: `kling-v3` は
  `/v1/images/generations`、複数参照の Omni ペア（`kling-v3-omni`、
  `kling-image-o1`）は `/v1/images/omni-image` を使います。ゲートウェイは
  モデルでルーティングしてタスクを投入し、タスクの完了後に OpenAI 形状で
  応答します。これらの上流は**URL のみ**で応答します——
  `response_format: "b64_json"` リクエストと編集リクエストはそれらの候補では
  拒否され、リスト外のモデルも同様に拒否されます。
- OpenAI 互換ルートでは、`qwen-image-*`、`wanx-*`、`wan2.*` ファミリのモデルに
  対してサイズ区切りが自動変換されます。

## 編集とストリーミング

`POST /v1/images/edits` は OpenAI のマルチパートアップロード（参照画像、
マスク、prompt）を受け付け、OpenAI 互換プロバイダーにはモデルフィールドだけを
書き換えて転送します。再エンコード結果はフェイルオーバーの各試行間でキャッシュ
されます。DashScope ホストでは参照画像がネイティブ方言に base64 data URI として
再エンコードされます——その方言にはマスクのフィールドがないため、マスク付きの
リクエストは候補ごとに拒否され、黙って落とされることはありません。決済は下の
1 枚ごとのルールを再利用します。

`stream: true` は `gpt-image-*` モデルに対して名前付きイベント SSE として提供
されます——`partial_image` と `completed` イベント、生成と編集の両ルートで
対応します。他のモデルは 400 のままです。用量は completed イベントから読み
取られ、未完了の納品——上流自身のエラーイベント、1 枚も完成しなかったストリーム、
読み取りの中断——は課金されません。

## 課金

候補が宣言した課金モードに従います:

- **1 枚ごと** —— 品質×サイズの価格表（任意のデフォルト価格付き）が単価を解決し、
  **実際に納品された**枚数を掛けます（4 枚要求して 2 枚受け取れば 2 枚分の請求）。
  どの行にも一致せずデフォルトもない価格表は、リクエストを未価格のままにします
  ——不明として記録され、無料とは異なります。
- **トークンごと** —— 上流が報告したトークン数を、候補の 100 万単価で計算します。

失敗したリクエスト、または 1 枚も納品しなかった HTTP 200 応答は課金されません。
価格付けされた各行は、何によって価格付けされたかのスナップショット（リクエスト
軸、要求数と納品数、単価）をリクエストログに携えて記録されます。

## 制限

- 画像ストリーミングは `gpt-image-*` ファミリの機能です——他のファミリは
  ストリーミング要求に 400 で応えます。
- 返される URL（とその有効期限）は上流に属します。このゲートウェイは画像バイトを
  再ホストしません。
