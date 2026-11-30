param(
    [string]$Hostname = "127.0.0.1",
    [int]$Port = 9000
)

$c = New-Object System.Net.Sockets.TcpClient($Hostname, $Port)
$buf = New-Object byte[] 256
$n = $c.GetStream().Read($buf, 0, 256)
[Text.Encoding]::ASCII.GetString($buf, 0, $n)
$c.Close()