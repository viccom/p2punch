// 封装 wails 生成的 App 绑定调用，组件统一经此调后端。
import * as App from '../../wailsjs/go/main/App'

export const connect = (opts) => App.Connect(opts)
export const disconnect = () => App.Disconnect()
export const sendText = (msg) => App.SendText(msg)
export const sendFile = (path) => App.SendFile(path)
export const selectFile = () => App.SelectFile()
export const selectDir = () => App.SelectDir()
export const setReceiveDir = (path) => App.SetReceiveDir(path)
export const speedtest = (mb) => App.Speedtest(mb)
export const addTunnelConfig = (cfg) => App.AddTunnelConfig(cfg)
export const removeTunnelConfig = (index) => App.RemoveTunnelConfig(index)
export const listTunnelConfigs = () => App.ListTunnelConfigs()
export const openTunnel = (i) => App.OpenTunnel(i)
export const updateTunnelConfig = (i, cfg) => App.UpdateTunnelConfig(i, cfg)
export const loadConfig = () => App.LoadConfig()
export const saveConnectConfig = (opts) => App.SaveConnectConfig(opts)
export const statPath = (path) => App.StatPath(path)
