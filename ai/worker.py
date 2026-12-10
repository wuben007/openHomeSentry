"""
AI Worker - 家庭录像视频流智能分析
移动侦测 / 目标检测(YOLO) / 区域入侵 / 人脸识别(家人/陌生人)
通过 HTTP 接收 Go 后端的抽帧任务，返回结构化事件
车牌识别不在支持范围内
"""
import os
import json
import time
import base64
import logging
from typing import List, Dict, Any, Optional

import cv2
import numpy as np
from fastapi import FastAPI, HTTPException
from pydantic import BaseModel
import uvicorn

logging.basicConfig(level=logging.INFO)
logger = logging.getLogger("ai-worker")

app = FastAPI(title="VMS AI Worker")

# ------- 配置 -------
MODEL_DIR = os.getenv("MODEL_DIR", "./models")
DETECTION_CONF = float(os.getenv("DETECTION_CONF", "0.5"))
MOTION_THRESHOLD = int(os.getenv("MOTION_THRESHOLD", "25"))
MOTION_MIN_AREA = int(os.getenv("MOTION_MIN_AREA", "500"))
# 人脸比对余弦相似度阈值（SFace 官方推荐 0.363；值越大越严格）
FACE_THRESHOLD = float(os.getenv("FACE_THRESHOLD", "0.363"))
FACE_SCORE = float(os.getenv("FACE_SCORE", "0.6"))

# ------- 请求/响应模型 -------
class FaceRef(BaseModel):
    name: str
    embedding: List[float]

class AnalyzeRequest(BaseModel):
    stream_id: str
    frame_b64: str
    event_time: Optional[str] = None
    rules: List[Dict[str, Any]] = []
    enable_motion: bool = True
    enable_object: bool = True
    enable_face: bool = False
    faces: List[FaceRef] = []   # 已注册的家人特征库

class Detection(BaseModel):
    label: str
    confidence: float
    bbox: List[float]

class Event(BaseModel):
    type: str
    label: str
    confidence: float
    bbox: List[float]

class AnalyzeResponse(BaseModel):
    stream_id: str
    detections: List[Detection]
    events: List[Event]

class EmbedRequest(BaseModel):
    frame_b64: str
    # 可选：给出人脸框 [x, y, w, h] 归一化坐标；不给则自动检测最大人脸
    bbox: Optional[List[float]] = None

class EmbedResponse(BaseModel):
    embedding: List[float]
    width: int
    height: int
    has_model: bool


# ------- 检测器 -------
class MotionDetector:
    """帧差法移动侦测"""
    def __init__(self, threshold=25, min_area=500):
        self.threshold = threshold
        self.min_area = min_area
        self.prev_gray = None

    def detect(self, frame: np.ndarray) -> List[Dict]:
        gray = cv2.cvtColor(frame, cv2.COLOR_BGR2GRAY)
        gray = cv2.GaussianBlur(gray, (21, 21), 0)
        if self.prev_gray is None:
            self.prev_gray = gray
            return []
        diff = cv2.absdiff(self.prev_gray, gray)
        self.prev_gray = gray
        _, thresh = cv2.threshold(diff, self.threshold, 255, cv2.THRESH_BINARY)
        thresh = cv2.dilate(thresh, None, iterations=2)
        contours, _ = cv2.findContours(thresh, cv2.RETR_EXTERNAL, cv2.CHAIN_APPROX_SIMPLE)
        events = []
        h, w = frame.shape[:2]
        for cnt in contours:
            area = cv2.contourArea(cnt)
            if area < self.min_area:
                continue
            x, y, bw, bh = cv2.boundingRect(cnt)
            events.append({
                "type": "motion",
                "label": "motion",
                "confidence": min(area / (w * h) * 10, 1.0),
                "bbox": [x/w, y/h, bw/w, bh/h],
            })
        return events


class YOLODetector:
    """YOLO 目标检测（支持 ultralytics 或 OpenCV DNN）"""
    def __init__(self, model_path: str, conf=0.5):
        self.conf = conf
        self.model = None
        self.backend = None
        if os.path.exists(model_path):
            try:
                from ultralytics import YOLO
                self.model = YOLO(model_path)
                self.backend = "ultralytics"
                logger.info(f"YOLO loaded via ultralytics: {model_path}")
            except ImportError:
                self._load_opencv_dnn(model_path)
        else:
            logger.warning(f"YOLO model not found: {model_path}, object detection disabled")

    def _load_opencv_dnn(self, model_path):
        weights = model_path
        config = model_path.replace(".onnx", ".cfg").replace(".weights", ".cfg")
        if os.path.exists(config):
            self.net = cv2.dnn.readNetFromDarknet(config, weights)
            self.backend = "opencv_dnn"
            layer_names = self.net.getLayerNames()
            self.output_layers = [layer_names[i-1] for i in self.net.getUnconnectedOutLayers().flatten()]
            logger.info(f"YOLO loaded via OpenCV DNN: {model_path}")

    def detect(self, frame: np.ndarray, target_classes: Optional[List[str]] = None) -> List[Dict]:
        if self.backend == "ultralytics":
            results = self.model(frame, conf=self.conf, verbose=False)
            out = []
            h, w = frame.shape[:2]
            for r in results:
                if r.boxes is None: continue
                for box in r.boxes:
                    label = self.model.names[int(box.cls)]
                    if target_classes and label not in target_classes: continue
                    x1, y1, x2, y2 = box.xyxy[0].tolist()
                    out.append({
                        "label": label,
                        "confidence": float(box.conf),
                        "bbox": [x1/w, y1/h, (x2-x1)/w, (y2-y1)/h],
                    })
            return out
        elif self.backend == "opencv_dnn":
            h, w = frame.shape[:2]
            blob = cv2.dnn.blobFromImage(frame, 0.00392, (416,416), (0,0,0), True, crop=False)
            self.net.setInput(blob)
            outputs = self.net.forward(self.output_layers)
            out = []
            coco = ["person","bicycle","car","motorcycle","airplane","bus","train","truck","boat","traffic light",
                    "fire hydrant","stop sign","parking meter","bench","bird","cat","dog","horse","sheep","cow",
                    "elephant","bear","zebra","giraffe","backpack","umbrella","handbag","tie","suitcase","frisbee",
                    "skis","snowboard","sports ball","kite","baseball bat","baseball glove","skateboard","surfboard",
                    "tennis racket","bottle","wine glass","cup","fork","knife","spoon","bowl","banana","apple",
                    "sandwich","orange","broccoli","carrot","hot dog","pizza","donut","cake","chair","couch",
                    "potted plant","bed","dining table","toilet","tv","laptop","mouse","remote","keyboard","cell phone",
                    "microwave","oven","toaster","sink","refrigerator","book","clock","vase","scissors","teddy bear",
                    "hair drier","toothbrush"]
            for output in outputs:
                for det in output:
                    scores = det[5:]
                    cls = int(np.argmax(scores))
                    conf = float(scores[cls])
                    if conf < self.conf: continue
                    label = coco[cls] if cls < len(coco) else str(cls)
                    if target_classes and label not in target_classes: continue
                    cx, cy, bw, bh = det[0]*w, det[1]*h, det[2]*w, det[3]*h
                    out.append({"label": label, "confidence": conf,
                                "bbox": [(cx-bw/2)/w, (cy-bh/2)/h, bw/w, bh/h]})
            return out
        return []


class FaceRecognizer:
    """人脸识别：检测人脸 + SFace 特征嵌入 + 余弦比对
    模型文件（放到 MODEL_DIR）：
      - face_detection_yunet_2023mar.onnx  (可选，检测更准；缺失时用 Haar)
      - face_recognition_sface_2021dec.onnx (必需，用于注册与比对)
    无 SFace 模型时降级：只检测人脸，一律输出 face_unknown，流程不中断。
    """
    def __init__(self, model_dir: str, threshold: float):
        self.threshold = threshold
        self.embedder = None
        self.detector = None
        self.detector_type = "haar"
        self.has_model = False

        # 人脸检测器：优先 YuNet
        yunet = os.path.join(model_dir, "face_detection_yunet_2023mar.onnx")
        haar = os.path.join(cv2.data.haarcascades, "haarcascade_frontalface_default.xml")
        if os.path.exists(yunet):
            try:
                self.detector = cv2.FaceDetectorYN.create(yunet, "", (320, 320), 0.8, 0.3, 5000)
                self.detector_type = "yunet"
                logger.info("face detector: YuNet")
            except Exception as e:
                logger.warning(f"YuNet init failed: {e}, fallback to Haar")
        if self.detector is None and os.path.exists(haar):
            self.detector = cv2.CascadeClassifier(haar)
            logger.info("face detector: Haar cascade")

        # 特征提取器：SFace
        sface = os.path.join(model_dir, "face_recognition_sface_2021dec.onnx")
        if os.path.exists(sface):
            try:
                self.embedder = cv2.FaceRecognizerSF.create(sface, "")
                self.has_model = True
                logger.info("face embedder: SFace")
            except Exception as e:
                logger.warning(f"SFace init failed: {e}")
        if not self.has_model:
            logger.warning(f"SFace model not found at {sface}; face matching disabled (will output face_unknown)")

    def _detect(self, frame: np.ndarray) -> List:
        """返回人脸框列表。YuNet 返回 14 维 (x,y,w,h,5点,score)，Haar 返回 4 维"""
        h, w = frame.shape[:2]
        boxes = []
        if self.detector_type == "yunet" and self.detector is not None:
            self.detector.setInputSize((w, h))
            _, faces = self.detector.detect(frame)
            if faces is not None:
                boxes = [f for f in faces]
        elif self.detector is not None:
            gray = cv2.cvtColor(frame, cv2.COLOR_BGR2GRAY)
            found = self.detector.detectMultiScale(gray, scaleFactor=1.1, minNeighbors=4, minSize=(40, 40))
            boxes = [[float(x), float(y), float(bw), float(bh)] for (x, y, bw, bh) in found]
        return boxes

    @staticmethod
    def _box_xywh(box) -> List[float]:
        return [float(box[0]), float(box[1]), float(box[2]), float(box[3])]

    def embed(self, frame: np.ndarray, bbox_norm: Optional[List[float]] = None) -> Optional[List[float]]:
        """提取单张人脸特征向量；无模型返回 None"""
        if self.embedder is None:
            return None
        boxes = self._detect(frame)
        if bbox_norm and len(bbox_norm) == 4:
            h, w = frame.shape[:2]
            x, y, bw, bh = bbox_norm
            boxes = [[x*w, y*h, bw*w, bh*h]]
        if not boxes:
            return None
        # 取最大的人脸
        box = max(boxes, key=lambda b: b[2]*b[3])
        feat = self._embed_box(frame, box)
        return feat

    def _embed_box(self, frame: np.ndarray, box) -> Optional[List[float]]:
        if self.embedder is None: return None
        arr = np.array(box, dtype=np.float32).flatten()
        aligned = self.embedder.alignCrop(frame, arr)
        feat = self.embedder.feature(aligned)
        return [float(v) for v in feat.flatten()]

    def recognize(self, frame: np.ndarray, faces: List[FaceRef]) -> List[Dict]:
        """检测画面中的人脸并与家人库比对，输出事件"""
        events = []
        h, w = frame.shape[:2]
        boxes = self._detect(frame)
        if not boxes:
            return events
        for box in boxes:
            x, y, bw, bh = self._box_xywh(box)
            bbox_norm = [x/w, y/h, bw/w, bh/h]
            matched_name = None
            best = 0.0
            if self.embedder is not None and faces:
                try:
                    feat = self._embed_box(frame, box)
                    if feat is not None:
                        for ref in faces:
                            if not ref.embedding: continue
                            sim = cosine_similarity(feat, ref.embedding)
                            if sim > best:
                                best = sim; matched_name = ref.name
                except Exception as e:
                    logger.warning(f"face match failed: {e}")
            if matched_name and best >= self.threshold:
                events.append({
                    "type": "face_known", "label": matched_name,
                    "confidence": min(best, 1.0), "bbox": bbox_norm,
                })
            else:
                events.append({
                    "type": "face_unknown", "label": "stranger",
                    "confidence": FACE_SCORE, "bbox": bbox_norm,
                })
        return events


def cosine_similarity(a: List[float], b: List[float]) -> float:
    va, vb = np.array(a, dtype=np.float32), np.array(b, dtype=np.float32)
    if va.size != vb.size or va.size == 0: return 0.0
    denom = np.linalg.norm(va) * np.linalg.norm(vb)
    if denom == 0: return 0.0
    return float(np.dot(va, vb) / denom)


# ------- 全局检测器 -------
motion_detector = MotionDetector(MOTION_THRESHOLD, MOTION_MIN_AREA)
yolo = YOLODetector(os.path.join(MODEL_DIR, "yolo.onnx"), DETECTION_CONF)
face_recognizer = FaceRecognizer(MODEL_DIR, FACE_THRESHOLD)
motion_history: Dict[str, List[float]] = {}


def point_in_polygon(x, y, points):
    """射线法判断点是否在多边形内（points 归一化 0-1）"""
    n = len(points)
    inside = False
    j = n - 1
    for i in range(n):
        xi, yi = points[i]["x"], points[i]["y"]
        xj, yj = points[j]["x"], points[j]["y"]
        if ((yi > y) != (yj > y)) and (x < (xj - xi) * (y - yi) / (yj - yi + 1e-9) + xi):
            inside = not inside
        j = i
    return inside


def check_rules(detections, rules):
    """区域入侵 / 越界 / 连续性检测"""
    events = []
    for rule in rules:
        rtype = rule.get("type")
        points = rule.get("points", [])
        classes = rule.get("classes", "person,car").split(",")
        min_score = rule.get("min_score", 0.5)
        if not points: continue
        center_hits = 0
        for det in detections:
            if det["label"] not in classes or det["confidence"] < min_score: continue
            x, y, bw, bh = det["bbox"]
            cx, cy = x + bw/2, y + bh/2
            hit = point_in_polygon(cx, cy, points)
            if rtype == "region" and hit:
                events.append({"type": "region", "label": det["label"],
                               "confidence": det["confidence"], "bbox": det["bbox"]})
                center_hits += 1
            elif rtype == "line" and hit:
                events.append({"type": "line", "label": det["label"],
                               "confidence": det["confidence"], "bbox": det["bbox"]})
                center_hits += 1
        # 连续性：连续 N 帧有目标
        if center_hits > 0:
            key = rule.get("id", "default")
            hist = motion_history.setdefault(key, [])
            hist.append(time.time())
            if len(hist) >= 5 and hist[-1] - hist[-5] <= 10:
                events.append({"type": "continuous", "label": "continuous_" + rule.get("name", "rule"),
                               "confidence": 0.85, "bbox": []})
                motion_history[key] = []
        else:
            motion_history[rule.get("id", "default")] = []
    return events


def decode_frame(frame_b64: str) -> np.ndarray:
    try:
        frame_bytes = base64.b64decode(frame_b64)
        nparr = np.frombuffer(frame_bytes, np.uint8)
        frame = cv2.imdecode(nparr, cv2.IMREAD_COLOR)
        if frame is None:
            raise ValueError("invalid frame")
        return frame
    except Exception as e:
        raise HTTPException(400, f"decode frame failed: {e}")


@app.get("/health")
def health():
    return {"status": "ok", "yolo": yolo.backend or "none",
            "face_detector": face_recognizer.detector_type if face_recognizer.detector else "none",
            "face_model": face_recognizer.has_model}


@app.post("/face/embed", response_model=EmbedResponse)
def face_embed(req: EmbedRequest):
    """为注册家人提取人脸特征向量"""
    frame = decode_frame(req.frame_b64)
    h, w = frame.shape[:2]
    feat = face_recognizer.embed(frame, req.bbox)
    if feat is None:
        raise HTTPException(422, "no face detected or SFace model missing")
    return EmbedResponse(embedding=feat, width=w, height=h, has_model=True)


@app.post("/analyze", response_model=AnalyzeResponse)
def analyze(req: AnalyzeRequest):
    frame = decode_frame(req.frame_b64)

    detections = []
    events = []
    if req.enable_motion:
        events.extend(motion_detector.detect(frame))
    if req.enable_object:
        detections = yolo.detect(frame, ["person", "car", "truck", "bus", "bicycle", "motorcycle"])
        for det in detections:
            etype = "person" if det["label"] == "person" else "vehicle"
            events.append({"type": etype, "label": det["label"],
                           "confidence": det["confidence"], "bbox": det["bbox"]})
    if req.rules:
        events.extend(check_rules(detections, req.rules))
    if req.enable_face:
        events.extend(face_recognizer.recognize(frame, req.faces))

    # 去重与置信度过滤
    seen = set()
    unique = []
    for e in events:
        k = (e["type"], e["label"], tuple(round(x,2) for x in e["bbox"]))
        if k in seen: continue
        seen.add(k)
        unique.append(e)

    return AnalyzeResponse(stream_id=req.stream_id, detections=detections, events=unique)


if __name__ == "__main__":
    uvicorn.run(app, host="0.0.0.0", port=int(os.getenv("PORT", "8000")))
