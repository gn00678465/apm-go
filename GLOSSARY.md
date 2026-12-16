# apm-go 部署

apm-go 把套件的 primitive 寫到各個 target 時，用來稱呼寫出檔案的方式。每個部署出的路徑必定是複製部署、投影、轉寫三者之一；扇出描述的是 primitive 和 target 的數量關係，和這三者並存。

## Language

**扇出 (fan-out)**:
一個 primitive 在一次部署中部署給一個以上 target，不論這些 target 是否共用同一個位置。
_Avoid_: 多目標部署

**複製部署 (copy deploy)**:
部署出的是格式和來源相同的一般檔案，不連回來源，之後來源改了也不會跟著變。
_Avoid_: 扇出、實體化、副本

**投影 (projection)**:
部署出的路徑是指回來源的 symlink（Windows 上也可以是 junction），內容一定和來源相同，檔名可以不同。沒有實際建出連結的路徑不算投影，即使在 `apm-go global` 下。
_Avoid_: symlink deploy、連結部署

**轉寫 (conversion)**:
部署出的檔案格式和來源不同，由 apm-go 依 target 的格式重新產生。轉寫的檔案一定是一般檔案。
_Avoid_: 轉換部署
