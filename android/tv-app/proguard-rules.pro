-keep class dev.jdtech.mpv.** { *; }
-keep class org.jellyfin.media3.** { *; }
-keep class com.mooncast.player.** { *; }
-keep class com.mooncast.core.** { *; }
-keep class com.mooncast.app.** { *; }

# pinyin4j：通过类名反射/资源读取加载拼音字典，必须保留类与 pinyindb 资源
-keep class net.sourceforge.pinyin4j.** { *; }
-keep class com.hp.hpl.sparta.** { *; }
-keep class com.hp.hpl.sparta.xpath.** { *; }
-dontwarn net.sourceforge.pinyin4j.**
-dontwarn com.hp.hpl.sparta.**
# 低配包不携带 libmpv，相关类在低配包中允许缺失
-dontwarn dev.jdtech.mpv.**
