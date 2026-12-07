package config

import "api-oa-integrator/database"

type SnbConfig struct {
	Id         string   `json:"id,omitempty"`
	Name       string   `json:"name,omitempty"`
	Username   string   `json:"username,omitempty"`
	Password   string   `json:"password,omitempty"`
	Endpoint   string   `json:"endpoint"`
	Facilities []string `json:"facilities"`
	Devices    []string `json:"devices"`
}

type IntegratorConfig struct {
	Id                string `json:"id,omitempty"`
	ServiceProviderId string `json:"serviceProviderId,omitempty"`
	Name              string `json:"name,omitempty"`
	DisplayName       string `json:"displayName,omitempty"`
	IntegratorName    string `json:"integratorName,omitempty"`
	Url               string `json:"url,omitempty"`
	// Groups replace the config-level clientId and providerId. One config
	// covers several sites - `name` is uniquely indexed, so sites sharing an
	// integrator cannot be separate rows - and each site owns its own pair.
	// Stored in integrator_site / integrator_site_facility; the JSON shape is
	// kept for the API.
	Groups             []PlazaGroup           `json:"groups"`
	InsecureSkipVerify bool                   `json:"insecureSkipVerify,omitempty"`
	Extra              map[string]string      `json:"extra,omitempty"`
	TaxRate            float64                `json:"taxRate"`
	Surcharge          float64                `json:"surcharge"`
	SurchargeType      database.SurchargeType `json:"surchargeType,omitempty"`
	// LeaveLoopTimeoutSec is how long entry waits for LEAVE_LOOP before the
	// vendor session is cancelled. 0 on create means the default.
	LeaveLoopTimeoutSec int32 `json:"leaveLoopTimeoutSec"`
}

// PlazaGroup is one site: the providerId S&B expects, the clientId the vendor
// issued, the vendor location they map to, and the OA facilities it covers.
// ApiKey and ApiSecret are Setel's, issued per site.
type PlazaGroup struct {
	ProviderId       int32  `json:"providerId,omitempty"`
	ClientId         string `json:"clientId,omitempty"`
	VendorLocationId string `json:"vendorLocationId,omitempty"`
	ApiKey           string `json:"apiKey,omitempty"`
	ApiSecret        string `json:"apiSecret,omitempty"`
	// LeaveLoopTimeoutSec overrides the config's value for this site; nil
	// uses the config's.
	LeaveLoopTimeoutSec *int32 `json:"leaveLoopTimeoutSec,omitempty"`
	// Lanes limits the site to these entry lanes (S&B device numbers) and
	// takes them from the facility's other sites. Empty serves every lane.
	Lanes      []string `json:"lanes"`
	Facilities []string `json:"facilities"`
}
