# Copyright (C) 2016 Openwrt.org
#
# This is free software, licensed under the Apache License, Version 2.0 .
#

include $(TOPDIR)/rules.mk

LUCI_TITLE:=LuCI support for wolplus From sundaqiang
LUCI_DEPENDS:=+etherwake +curl +lua-cjson
LUCI_PKGARCH:=all
PKG_VERSION:=2.2
PKG_RELEASE:=20261203
PKG_MAINTAINER:=sundaqiang

# postinst MUST be defined before the luci.mk include: luci.mk calls
# BuildPackage at its end and its `ifndef .../postinst` guard only sees
# definitions parsed earlier.
define Package/luci-app-wolplus/postinst
#!/bin/sh
[ "$${IPKG_NO_SCRIPT}" = "1" ] && exit 0
[ -n "$${IPKG_INSTROOT}" ] && exit 0
chmod 755 /www/cgi-bin/rapi 2>/dev/null
chmod 755 /usr/share/wolplus/wol-rdp-login 2>/dev/null
rm -f /usr/share/wolplus/wol-rdp-login.py
rm -f /www/cgi-bin/wolplus-api 2>/dev/null
if ! uci -q get wolplus.main >/dev/null 2>&1; then uci -q set wolplus.main=api; uci -q commit wolplus; fi
if ! uci -q get uhttpd.main.interpreter | grep -q '\.lua=/usr/bin/lua'; then
	uci -q add_list uhttpd.main.interpreter='.lua=/usr/bin/lua'
	uci commit uhttpd
fi
rm -f /tmp/luci-indexcache
/etc/init.d/uhttpd restart 2>/dev/null
exit 0
endef

include $(TOPDIR)/feeds/luci/luci.mk

# call BuildPackage - OpenWrt buildroot signature