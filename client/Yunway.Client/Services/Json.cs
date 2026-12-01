using System.IO;
using System.Runtime.Serialization.Json;
using System.Text;

namespace Yunway.Client.Services
{
    /// <summary>JSON 序列化（使用 .NET Framework 自带的 DataContractJsonSerializer，不依赖第三方库）。</summary>
    internal static class Json
    {
        private static readonly DataContractJsonSerializerSettings Settings = new DataContractJsonSerializerSettings
        {
            UseSimpleDictionaryFormat = true,
        };

        public static string Serialize<T>(T value)
        {
            var ser = new DataContractJsonSerializer(typeof(T), Settings);
            using (var ms = new MemoryStream())
            {
                ser.WriteObject(ms, value);
                return Encoding.UTF8.GetString(ms.ToArray());
            }
        }

        public static T Deserialize<T>(string json)
        {
            var ser = new DataContractJsonSerializer(typeof(T), Settings);
            using (var ms = new MemoryStream(Encoding.UTF8.GetBytes(json)))
            {
                return (T)ser.ReadObject(ms);
            }
        }

        public static T Deserialize<T>(byte[] utf8)
        {
            var ser = new DataContractJsonSerializer(typeof(T), Settings);
            using (var ms = new MemoryStream(utf8))
            {
                return (T)ser.ReadObject(ms);
            }
        }
    }
}
