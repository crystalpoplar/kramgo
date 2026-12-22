# kramgo

To execute build-deploy, stop the services on ubuntu, run this from repo root in PowerShell as admin:
powershell -ExecutionPolicy Bypass -File .\scripts\build-and-upload-kramgo.ps1

To execute install in ubuntu, run:
sudo sed -i 's/\r$//' /home/dtk1376/install-kramgo-ollama.sh
sudo chmod 755 /home/dtk1376/install-kramgo-ollama.sh
sudo /home/dtk1376/install-kramgo-ollama.sh

## Decisions endpoint

When running with `-serve`, the service exposes `POST /api/decisions` for intent classification.
This endpoint validates required fields (`model`, `prompt`, `ask`), translates the request into an Ollama System One request, and forwards it to Ollama's `/v1/systemone` endpoint.

### Yes/no request

```json
{
  "model": "llama3.2",
  "prompt": "I was charged twice for my subscription, please return the extra $20.",
  "ask": "Is a refund being requested?"
}
```

Response shape:

```json
{"boolean":true,"certainty":97,"model":"llama3.2","provider":"ollama"}
```

### Multiple-choice request

```json
{
  "model": "llama3.2",
  "prompt": "The app crashes every time I export a PDF.",
  "ask": "Which team should handle this?",
  "choices": {
    "billing": "Payments, invoices, and refunds",
    "technical": "Software bugs, crashes, and errors",
    "general": "Account questions or feedback"
  }
}
```

Response shape:

```json
{"choice":"technical","certainty":91,"model":"llama3.2","provider":"ollama"}
```