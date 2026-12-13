// 远程桌面控件互操作类型的替身，只用于在非 Windows 上做编译检查。
// 成员名称和类型与 Windows 11 上由 Build Tools 2022 从 mstscax.dll 生成的
// Interop.MSTSCLib.dll、AxInterop.MSTSCLib.dll 一致（2026-12-01 用反射逐项核对过），只包含云栈客户端用到的成员。
using System;
using System.Windows.Forms;

namespace MSTSCLib
{
    public enum ExtendedDisconnectReasonCode
    {
        exDiscReasonNoInfo = 0,
    }

    // IMsRdpClientAdvancedSettings8（tlbimp 会把基接口的成员全部展开到派生接口上）
    public interface IMsRdpClientAdvancedSettings8
    {
        int Compress { get; set; }                 // IMsTscAdvancedSettings: long
        int RDPPort { get; set; }                  // IMsRdpClientAdvancedSettings: long
        int EnableWindowsKey { get; set; }         // long
        bool SmartSizing { get; set; }             // VARIANT_BOOL
        bool GrabFocusOnConnect { get; set; }      // VARIANT_BOOL
        string LoadBalanceInfo { get; set; }       // BSTR
        int PerformanceFlags { get; set; }         // long
        bool NotifyTSPublicKey { get; set; }       // VARIANT_BOOL
        bool EnableAutoReconnect { get; set; }     // IMsRdpClientAdvancedSettings2: VARIANT_BOOL
        uint AuthenticationLevel { get; set; }     // IMsRdpClientAdvancedSettings4: unsigned int
        bool RedirectClipboard { get; set; }       // IMsRdpClientAdvancedSettings5: VARIANT_BOOL
        uint NetworkConnectionType { get; set; }   // IMsRdpClientAdvancedSettings7: unsigned int
        bool BandwidthDetection { get; set; }      // IMsRdpClientAdvancedSettings8: VARIANT_BOOL
    }

    public interface IMsTscNonScriptable
    {
        void ResetPassword();
        string ClearTextPassword { set; }          // 只写
    }

    public interface IMsRdpExtendedSettings
    {
        void set_Property(string name, ref object value);
    }

    public interface IMsRdpClientNonScriptable5 : IMsTscNonScriptable
    {
        new string ClearTextPassword { set; }
        bool PromptForCredentials { get; set; }          // NonScriptable3
        bool NegotiateSecurityLayer { get; set; }        // NonScriptable3
        bool EnableCredSspSupport { get; set; }          // NonScriptable3
        bool AllowCredentialSaving { get; set; }         // NonScriptable4
        bool AllowPromptingForCredentials { get; set; }  // NonScriptable5
    }
}

namespace AxMSTSCLib
{
    public delegate void IMsTscAxEvents_OnDisconnectedEventHandler(object sender, IMsTscAxEvents_OnDisconnectedEvent e);
    public delegate void IMsTscAxEvents_OnLogonErrorEventHandler(object sender, IMsTscAxEvents_OnLogonErrorEvent e);
    public delegate void IMsTscAxEvents_OnFatalErrorEventHandler(object sender, IMsTscAxEvents_OnFatalErrorEvent e);
    // 接口里 pfContinueLogon 是 [out, retval]，aximp 把它变成了事件处理函数的返回值：返回 true 继续登录。
    public delegate bool IMsTscAxEvents_OnReceivedTSPublicKeyEventHandler(object sender, IMsTscAxEvents_OnReceivedTSPublicKeyEvent e);

    public class IMsTscAxEvents_OnDisconnectedEvent
    {
        public int discReason;
        public IMsTscAxEvents_OnDisconnectedEvent(int discReason) { this.discReason = discReason; }
    }

    public class IMsTscAxEvents_OnLogonErrorEvent
    {
        public int lError;
        public IMsTscAxEvents_OnLogonErrorEvent(int lError) { this.lError = lError; }
    }

    public class IMsTscAxEvents_OnFatalErrorEvent
    {
        public int errorCode;
        public IMsTscAxEvents_OnFatalErrorEvent(int errorCode) { this.errorCode = errorCode; }
    }

    public class IMsTscAxEvents_OnNetworkStatusChangedEvent : EventArgs
    {
        public uint qualityLevel;
        public int rtt;
    }

    public class IMsTscAxEvents_OnRemoteDesktopSizeChangeEvent : EventArgs
    {
        public int width;
        public int height;
    }

    public class IMsTscAxEvents_OnReceivedTSPublicKeyEvent
    {
        public string publicKey;
        public IMsTscAxEvents_OnReceivedTSPublicKeyEvent(string publicKey) { this.publicKey = publicKey; }
    }

    public class AxMsRdpClient9NotSafeForScripting : AxHost
    {
        public AxMsRdpClient9NotSafeForScripting() : base("a3bc03a0-041d-42e3-ad22-882b7865c9c5") { }

        public virtual string Server { get; set; }
        public virtual string Domain { get; set; }
        public virtual string UserName { get; set; }
        public virtual int DesktopWidth { get; set; }
        public virtual int DesktopHeight { get; set; }
        public virtual int ColorDepth { get; set; }
        public virtual string ConnectingText { get; set; }
        public virtual string DisconnectedText { get; set; }
        public virtual string FullScreenTitle { set { } }    // 只写
        public virtual bool FullScreen { get; set; }
        public virtual short Connected { get { return 0; } }
        public virtual MSTSCLib.IMsRdpClientAdvancedSettings8 AdvancedSettings9 { get { return null; } }
        public virtual MSTSCLib.ExtendedDisconnectReasonCode ExtendedDisconnectReason { get { return 0; } }

        public virtual void Connect() { }
        public virtual void Disconnect() { }
        public virtual void SyncSessionDisplaySettings() { }
        public virtual string GetErrorDescription(uint disconnectReason, uint extendedDisconnectReason) { return null; }
        public virtual void UpdateSessionDisplaySettings(uint ulDesktopWidth, uint ulDesktopHeight, uint ulPhysicalWidth,
            uint ulPhysicalHeight, uint ulOrientation, uint ulDesktopScaleFactor, uint ulDeviceScaleFactor) { }

        public event EventHandler OnConnected;
        public event EventHandler OnLoginComplete;
        public event EventHandler OnEnterFullScreenMode;
        public event EventHandler OnLeaveFullScreenMode;
        public event EventHandler<IMsTscAxEvents_OnNetworkStatusChangedEvent> OnNetworkStatusChanged;
        public event EventHandler<IMsTscAxEvents_OnRemoteDesktopSizeChangeEvent> OnRemoteDesktopSizeChange;
        public event IMsTscAxEvents_OnDisconnectedEventHandler OnDisconnected;
        public event IMsTscAxEvents_OnLogonErrorEventHandler OnLogonError;
        public event IMsTscAxEvents_OnFatalErrorEventHandler OnFatalError;
        public event IMsTscAxEvents_OnReceivedTSPublicKeyEventHandler OnReceivedTSPublicKey;

        // 让编译器不报"事件从未使用"的警告
        internal void RaiseAll()
        {
            if (OnConnected != null) OnConnected(this, EventArgs.Empty);
            if (OnLoginComplete != null) OnLoginComplete(this, EventArgs.Empty);
            OnEnterFullScreenMode?.Invoke(this, EventArgs.Empty);
            OnLeaveFullScreenMode?.Invoke(this, EventArgs.Empty);
            OnNetworkStatusChanged?.Invoke(this, new IMsTscAxEvents_OnNetworkStatusChangedEvent());
            OnRemoteDesktopSizeChange?.Invoke(this, new IMsTscAxEvents_OnRemoteDesktopSizeChangeEvent());
            if (OnDisconnected != null) OnDisconnected(this, new IMsTscAxEvents_OnDisconnectedEvent(0));
            if (OnLogonError != null) OnLogonError(this, new IMsTscAxEvents_OnLogonErrorEvent(0));
            if (OnFatalError != null) OnFatalError(this, new IMsTscAxEvents_OnFatalErrorEvent(0));
            if (OnReceivedTSPublicKey != null) OnReceivedTSPublicKey(this, new IMsTscAxEvents_OnReceivedTSPublicKeyEvent(""));
        }
    }
}
