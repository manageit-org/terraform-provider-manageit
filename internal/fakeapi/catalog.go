package fakeapi

import (
	"slices"
	"strconv"
)

// The catalog. Plan 1 upgrades to 2 and 3; image 13 is the new catalog entry of
// image 10, listed instead of it after SwapImage.
var (
	regions = []Object{{"id": 1, "name": "Tehran", "active": true, "ipv6_available": true}, {"id": 2, "name": "Karaj", "active": true, "ipv6_available": false}}
	plans   = []Object{
		{"id": 1, "name": "cloud-s", "vcpu": 1, "ram": 2048, "disk": 25, "monthly_price": 10, "hourly_price": 0.02, "active": true},
		{"id": 2, "name": "cloud-m", "vcpu": 2, "ram": 4096, "disk": 50, "monthly_price": 20, "hourly_price": 0.04, "active": true},
		{"id": 3, "name": "cloud-l", "vcpu": 4, "ram": 8192, "disk": 80, "monthly_price": 40, "hourly_price": 0.08, "active": true},
	}
	images = []Object{
		{"id": 10, "name": "Ubuntu 24.04", "os_family": "ubuntu", "version": "24.04", "min_ram": 512, "min_disk": 10, "active": true},
		{"id": 11, "name": "Ubuntu 22.04", "os_family": "ubuntu", "version": "22.04", "min_ram": 512, "min_disk": 10, "active": true},
		{"id": 12, "name": "Debian 12", "os_family": "debian", "version": "12", "min_ram": 512, "min_disk": 10, "active": true},
		{"id": 13, "name": "Ubuntu 24.04", "os_family": "ubuntu", "version": "24.04", "min_ram": 512, "min_disk": 10, "active": true},
	}
	flavors = []Object{{"id": 1, "name": "lb-s", "description": "Small", "monthly_price": 15, "hourly_price": 0.03, "active": true}}
)

func byID(list []Object, id int) Object {
	for _, o := range list {
		if num(o, "id") == id {
			return o
		}
	}
	return nil
}

func (f *Fake) catalog(parts []string) reply {
	switch {
	case parts[0] == "images":
		old := 13
		if f.SwapImage {
			old = 10
		}
		return data(slices.DeleteFunc(slices.Clone(images), func(o Object) bool { return num(o, "id") == old }))
	case parts[0] == "load-balancer-flavors":
		return data(flavors)
	case len(parts) == 1:
		list := slices.Clone(regions)
		if f.ReverseRegions {
			slices.Reverse(list)
		}
		return data(list)
	case len(parts) == 3 && parts[2] == "flavors":
		if id, err := strconv.Atoi(parts[1]); err == nil && byID(regions, id) != nil {
			return data(plans)
		}
	case len(parts) == 2:
		if id, err := strconv.Atoi(parts[1]); err == nil && byID(regions, id) != nil {
			return data(byID(regions, id))
		}
	}
	return notFound
}
