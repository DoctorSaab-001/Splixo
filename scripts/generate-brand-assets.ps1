$ErrorActionPreference = "Stop"

$RepoRoot = Split-Path -Parent $PSScriptRoot
$AssetDir = Join-Path $RepoRoot "assets"

$source = @'
using System;
using System.Drawing;
using System.Drawing.Drawing2D;
using System.Drawing.Imaging;
using System.IO;

public static class SplixoBrandAssets
{
    private static Color Navy = Color.FromArgb(10, 18, 30);

    public static void Generate(string directory, string logoPath)
    {
        Directory.CreateDirectory(directory);
        File.Copy(logoPath, Path.Combine(directory, "logo.png"), true);
        File.Copy(logoPath, Path.Combine(directory, "logo_clean.png"), true);
        string webAssets = Path.Combine(Path.GetDirectoryName(directory), "web", "assets");
        Directory.CreateDirectory(webAssets);
        File.Copy(logoPath, Path.Combine(webAssets, "logo.png"), true);
        using (Bitmap logo = new Bitmap(logoPath))
        {
            using (Bitmap jpg = new Bitmap(logo.Width, logo.Height, PixelFormat.Format24bppRgb))
            using (Graphics graphics = Graphics.FromImage(jpg))
            {
                graphics.Clear(Navy);
                graphics.DrawImage(logo, 0, 0, logo.Width, logo.Height);
                jpg.Save(Path.Combine(directory, "logo.jpg"), ImageFormat.Jpeg);
            }
            DrawBanner(Path.Combine(directory, "banner.jpg"), logo);
            string markPath = Path.Combine(directory, "logo-mark.png");
            using (Bitmap mark = RenderBadge(logo, 512, 724, 0.185f))
            {
                mark.Save(markPath, ImageFormat.Png);
                string iconPath = Path.Combine(directory, "icon.ico");
                WriteIcon(iconPath, mark);
                foreach (string favicon in new string[] {
                    Path.Combine(Path.GetDirectoryName(directory), "web", "favicon.ico"),
                    Path.Combine(webAssets, "favicon.ico")
                })
                    File.Copy(iconPath, favicon, true);
            }
            File.Copy(markPath, Path.Combine(webAssets, "logo-mark.png"), true);
            string uiPublicAssets = Path.Combine(Path.GetDirectoryName(directory), "ui_source", "public", "assets");
            if (Directory.Exists(uiPublicAssets))
                File.Copy(markPath, Path.Combine(uiPublicAssets, "logo-mark.png"), true);
        }
    }

    private static void DrawBanner(string path, Image logo)
    {
        using (Bitmap bitmap = new Bitmap(1600, 500, PixelFormat.Format24bppRgb))
        using (Graphics graphics = Graphics.FromImage(bitmap))
        {
            graphics.SmoothingMode = SmoothingMode.AntiAlias;
            graphics.Clear(Navy);
            using (LinearGradientBrush background = new LinearGradientBrush(
                new Rectangle(0, 0, 1600, 500), Color.FromArgb(17, 34, 51), Navy, 0f))
                graphics.FillRectangle(background, 0, 0, 1600, 500);

            graphics.DrawImage(logo, 86, 50, 400, 400);

            using (Font title = new Font("Segoe UI", 72, FontStyle.Bold, GraphicsUnit.Pixel))
            using (Font subtitle = new Font("Segoe UI", 24, FontStyle.Regular, GraphicsUnit.Pixel))
            using (LinearGradientBrush wordmark = new LinearGradientBrush(
                new Point(560, 165), new Point(1120, 165), Color.White, Color.FromArgb(112, 145, 255)))
            using (SolidBrush subtext = new SolidBrush(Color.FromArgb(172, 190, 204)))
            {
                graphics.DrawString("SPLIXO", title, wordmark, 560, 135);
                graphics.DrawString("MULTI-ADAPTER DOWNLOADS. CLEAR NETWORK CONTROL.", subtitle, subtext, 568, 235);
            }
            bitmap.Save(path, ImageFormat.Jpeg);
        }
    }

    // Source artwork is 1024x1024 with the rounded-square badge at (150,142)-(874,866)
    // and the V glyph centered near (512,496). The 512px badge below is the single
    // source of truth for both the in-app header logo and every icon size.
    private static Bitmap RenderBadge(Image logo, int size, int cropSide, float radiusRatio)
    {
        int badgeX = 150, badgeY = 142, badgeSize = 724;
        int side = Math.Min(cropSide, badgeSize);
        int x = Math.Max(badgeX, Math.Min(512 - side / 2, badgeX + badgeSize - side));
        int y = Math.Max(badgeY, Math.Min(496 - side / 2, badgeY + badgeSize - side));
        Bitmap frame = new Bitmap(size, size, PixelFormat.Format32bppArgb);
        using (Graphics graphics = Graphics.FromImage(frame))
        using (GraphicsPath path = new GraphicsPath())
        {
            Prepare(graphics, size);
            graphics.Clear(Color.Transparent);
            float d = size * radiusRatio * 2f;
            path.AddArc(0, 0, d, d, 180, 90);
            path.AddArc(size - d, 0, d, d, 270, 90);
            path.AddArc(size - d, size - d, d, d, 0, 90);
            path.AddArc(0, size - d, d, d, 90, 90);
            path.CloseFigure();
            graphics.SetClip(path);
            graphics.DrawImage(logo, new Rectangle(0, 0, size, size), new Rectangle(x, y, side, side), GraphicsUnit.Pixel);
        }
        return frame;
    }

    // Scale the exact logo-mark artwork used by the WPF header into every ICO frame.
    // Classic 32-bpp DIB frames (with an AND mask) avoid the alpha corruption WPF
    // produces when it converts PNG-compressed ICO frames into window/taskbar icons.
    private static void WriteIcon(string path, Image mark)
    {
        int[] sizes = new int[] { 16, 20, 24, 32, 40, 48, 64, 128, 256 };
        byte[][] images = new byte[sizes.Length][];
        for (int i = 0; i < sizes.Length; i++)
        {
            int s = sizes[i];
            using (Bitmap bitmap = new Bitmap(s, s, PixelFormat.Format32bppArgb))
            {
                using (Graphics graphics = Graphics.FromImage(bitmap))
                {
                    Prepare(graphics, s);
                    graphics.Clear(Color.Transparent);
                    graphics.DrawImage(mark, new Rectangle(0, 0, s, s),
                        new Rectangle(0, 0, mark.Width, mark.Height), GraphicsUnit.Pixel);
                }

                int maskStride = ((s + 31) / 32) * 4;
                byte[] color = new byte[s * s * 4];
                byte[] mask = new byte[maskStride * s];
                int p = 0;
                for (int y = s - 1; y >= 0; y--)
                {
                    for (int x = 0; x < s; x++)
                    {
                        Color pixel = bitmap.GetPixel(x, y);
                        color[p++] = pixel.B;
                        color[p++] = pixel.G;
                        color[p++] = pixel.R;
                        color[p++] = pixel.A;
                    }
                }

                using (MemoryStream stream = new MemoryStream())
                using (BinaryWriter data = new BinaryWriter(stream))
                {
                    data.Write((uint)40);                     // BITMAPINFOHEADER size
                    data.Write((int)s);                       // width
                    data.Write((int)(s * 2));                 // height: color + AND mask
                    data.Write((ushort)1);                    // planes
                    data.Write((ushort)32);                   // bits per pixel
                    data.Write((uint)0);                      // BI_RGB
                    data.Write((uint)(color.Length + mask.Length));
                    data.Write((int)0);
                    data.Write((int)0);
                    data.Write((uint)0);
                    data.Write((uint)0);
                    data.Write(color);
                    data.Write(mask);
                    images[i] = stream.ToArray();
                }
            }
        }

        using (FileStream file = File.Create(path))
        using (BinaryWriter writer = new BinaryWriter(file))
        {
            writer.Write((ushort)0);
            writer.Write((ushort)1);
            writer.Write((ushort)sizes.Length);
            int offset = 6 + 16 * sizes.Length;
            for (int i = 0; i < sizes.Length; i++)
            {
                byte dimension = sizes[i] == 256 ? (byte)0 : (byte)sizes[i];
                writer.Write(dimension);
                writer.Write(dimension);
                writer.Write((byte)0);
                writer.Write((byte)0);
                writer.Write((ushort)1);
                writer.Write((ushort)32);
                writer.Write((uint)images[i].Length);
                writer.Write((uint)offset);
                offset += images[i].Length;
            }
            for (int i = 0; i < images.Length; i++)
                writer.Write(images[i]);
        }
    }

    private static void Prepare(Graphics graphics, int size)
    {
        graphics.SmoothingMode = SmoothingMode.AntiAlias;
        graphics.InterpolationMode = InterpolationMode.HighQualityBicubic;
        graphics.PixelOffsetMode = PixelOffsetMode.HighQuality;
        graphics.CompositingQuality = CompositingQuality.HighQuality;
    }

}
'@

Add-Type -TypeDefinition $source -ReferencedAssemblies System.Drawing
$LogoPath = Join-Path $RepoRoot "ui_source\public\assets\logo.png"
if (-not (Test-Path $LogoPath)) {
    throw "The supplied Splixo logo was not found at $LogoPath"
}
[SplixoBrandAssets]::Generate($AssetDir, $LogoPath)
Write-Host "Generated Splixo artwork and Windows icon from $LogoPath"
