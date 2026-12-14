# Databases of IP ranges shipped with the wiki

`scripts/geodata.sh` puts DB-IP Lite "IP to Country Lite" and "IP to ASN
Lite" (CC BY 4.0, IP Geolocation by DB-IP, https://db-ip.com) here before
the program is built; they are embedded into it (`geoship.go`). The files
are not in the repository: they change every month. Without them the
program builds as well, and the statistics say that none are shipped.

The database of cities is too large for the program; the script puts it
next to it (`geo/`), the Docker image keeps it in `/usr/share/ewiki/geo/`.
