"""Stand-in for QuantGate's /infer endpoint, with the same request format.

It lets you test the Go gateway without the ONNX model files. To use the real
QuantGate instead, run its gateway (uvicorn app:app --port 8000) and point
MODEL_URL at http://localhost:8000/infer.

Run:  pip install fastapi uvicorn
      uvicorn app:app --port 8000
Then: MODEL_URL=http://localhost:8000/infer go run .
"""
import hashlib
import time

from fastapi import FastAPI
from pydantic import BaseModel

app = FastAPI(title="QuantGate stand-in")


class PredictRequest(BaseModel):
    request_key: str
    embedding_hint: list[float]
    force_low_confidence: bool = False


@app.post("/infer")
def infer(req: PredictRequest):
    time.sleep(0.05)  # pretend the model takes 50 ms
    digest = hashlib.sha256(req.request_key.encode()).digest()
    low = req.force_low_confidence
    return {
        "tier": "CLOUD_LLM_FALLBACK" if low else "QUALCOMM_EDGE_INT8",
        "latency_ms": 50.0,
        "result": {"class_id": digest[0] % 1000},
    }
