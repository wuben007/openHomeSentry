# AI 模型文件目录

把以下 ONNX 模型文件放到本目录（文件名必须一致）：

| 文件 | 用途 | 必需 | 来源 |
|---|---|---|---|
| `face_recognition_sface_2021dec.onnx` | 人脸特征提取（家人/陌生人比对） | 人脸识别必需 | OpenCV Zoo — face_recognition_sface |
| `face_detection_yunet_2023mar.onnx` | 人脸检测（比 Haar 更准） | 可选 | OpenCV Zoo — face_detection_yunet |
| `yolo.onnx` | 目标检测（人形/车辆） | 可选 | ultralytics YOLO 导出 |

## 下载方式（OpenCV Zoo）

SFace 与 YuNet 模型由 OpenCV 官方提供，下载地址：

```
https://github.com/opencv/opencv_zoo/tree/main/models/face_recognition_sface
https://github.com/opencv/opencv_zoo/tree/main/models/face_detection_yunet
```

进入对应目录的 `README.md`，里面有 `wget` 直链。下载后将 onnx 文件放到本目录并保持上表中的文件名。

## 不装模型会怎样

- **无 SFace**：人脸识别降级为「检测到人脸但一律记为陌生人」，注册家人时会提示「人脸特征提取失败」。其余分析（移动侦测、区域规则）不受影响。
- **无 YuNet**：自动回退到 OpenCV 自带的 Haar 级联检测器，可检测正面人脸。
- **无 yolo.onnx**：目标检测（人形/车辆）禁用，其余功能正常。

## 人脸识别阈值

通过环境变量 `FACE_THRESHOLD` 调整（默认 0.363，SFace 官方推荐值）。值越大越严格：调大可减少「误认家人」，但可能把家人判成陌生人。建议根据实际光照和摄像头角度微调。
