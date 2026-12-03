param([Parameter(Mandatory=$true)][string]$Exe)
$ErrorActionPreference='Stop'
Add-Type -AssemblyName System.Windows.Forms,System.Drawing
[Windows.Forms.Application]::EnableVisualStyles()
$a=[Reflection.Assembly]::LoadFrom((Resolve-Path $Exe).Path)
function Assert($test,$why){if(!$test){throw $why}}
$p=New-Object Windows.Forms.Panel
$argsForWorkspace = New-Object 'object[]' 1
$argsForWorkspace[0] = $p.PSObject.BaseObject
$w=$a.GetType('Yunway.Client.Forms.ServerWorkspace').GetConstructors()[0].Invoke($argsForWorkspace)
try {
    $groups=$p.Controls | Where-Object {$_ -is [Windows.Forms.ListBox]}
    Assert ($groups.DrawMode -eq 'OwnerDrawFixed') '分组仍使用系统选中条'
    Assert ($groups.ItemHeight -eq [int](34*$groups.DeviceDpi/96)) '分组行高错误'
    $field=$w.GetType().GetField('_list',[Reflection.BindingFlags]'Instance,NonPublic')
    $rows=$field.GetValue($w)
    $t=$a.GetType('Yunway.Client.Models.ServerItem')
    $list=[Activator]::CreateInstance([Collections.Generic.List``1].MakeGenericType($t))
    foreach($g in '测试','测试','运维','') {
        $s=[Activator]::CreateInstance($t); $s.Group=$g; $s.Id=[Guid]::NewGuid().ToString(); $s.Name='授权设备'; $list.Add($s)
    }
    $w.SetServers($list,'')
    Assert ($groups.Items[0].Count -eq 4 -and $rows.Items.Count -eq 4) '全部服务器数量错误'
    $item=$groups.Items | Where-Object Name -eq '测试'
    Assert ($item.Count -eq 2) '测试分组数量错误'
    $groups.SelectedItem=$item
    Assert ($rows.Items.Count -eq 2) '测试分组筛选错误'
    $w.SetServers($list,'')
    Assert ($groups.SelectedItem.Name -eq '测试') '刷新丢失分组选中状态'
    $groups.SelectedIndex=0
    Assert ($rows.Items.Count -eq 4) '切回全部后列表未恢复'
    Write-Host '分组绘制模式、行高、数量、筛选及刷新后保留选中：通过。'
} finally { $w.Dispose(); $p.Dispose() }
