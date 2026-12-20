import React, { useEffect, useState } from "react";
import {
  Control,
  Controller,
  SubmitHandler,
  useFieldArray,
  useForm,
  UseFormRegister,
  useWatch,
} from "react-hook-form";
import {
  Button,
  Checkbox,
  Chip,
  Container,
  FormControlLabel,
  ListSubheader,
  MenuItem,
  Radio,
  RadioGroup,
  TextField,
  Tooltip,
  tooltipClasses,
  TooltipProps,
} from "@mui/material";
import { useNavigate, useParams } from "react-router-dom";
import { useMutation, useQuery } from "react-query";
import {
  createIntegratorConfig,
  getIntegratorConfig,
  getIntegrators,
  getOAConfigs,
  IntegratorConfigs,
  OAConfigResponse,
  PlazaGroup,
  SurchargeType,
  updateIntegratorConfig,
} from "../../api/config";
import Typography from "@mui/material/Typography";
import InfoIcon from "@mui/icons-material/Info";
import { styled } from "@mui/material/styles";
import { AdminOnly } from "../../components/auth-guard";

interface FormData {
  url: string;
  name: string;
  displayName: string;
  integratorName?: string;
  serviceProviderId: string;
  taxRate: number;
  surcharge: number;
  surchargeType: SurchargeType;
  leaveLoopTimeoutSec: number;
  isInsecure: boolean;
  groups: {
    providerId: string;
    clientId: string;
    vendorLocationId: string;
    apiKey: string;
    apiSecret: string;
    // Empty uses the config's timeout.
    leaveLoopTimeoutSec: string;
    // Comma-separated entry lanes; empty serves every lane no site lists,
    // '*' every lane, '!5' never lane 5.
    lanes: string;
    // Objects rather than plain strings: useFieldArray cannot manage an array
    // of primitives. Flattened back to string[] on submit.
    facilities: { facility: string }[];
  }[];
  extra: any[];
}

// "1225: TEST" - the OA facility ID, then the OA config that lists it. A
// facility belonging to no OA config shows its ID alone.
const facilityLabel = (
  facility: string | undefined,
  oaConfigs: OAConfigResponse[],
) => {
  if (!facility) return "(unset)";
  const name = oaConfigs.find((c) => (c.facilities || []).includes(facility))
    ?.name;
  return name ? `${facility}: ${name}` : facility;
};

// Its own component because useFieldArray is a hook and the facility list is
// nested one per site, so it cannot be called in the render loop above.
const GroupFacilities = ({
  control,
  groupIndex,
  isEditing,
  oaConfigs,
}: {
  control: Control<FormData>;
  groupIndex: number;
  isEditing: boolean;
  oaConfigs: OAConfigResponse[];
}) => {
  const { fields, append, remove } = useFieldArray({
    control,
    name: `groups.${groupIndex}.facilities` as const,
  });

  // Facilities are only appended and removed, never edited in place, so
  // `fields` is current enough to both render the chips and disable the
  // picker entries already taken.
  const taken = new Set(fields.map((f) => f.facility).filter(Boolean));

  return (
    <div className="mt-4">
      <div className="flex flex-wrap gap-2 mb-2">
        {fields.length === 0 && (
          <Typography variant="body2">No facilities</Typography>
        )}
        {fields.map((field, i) => (
          <Chip
            key={field.id}
            label={facilityLabel(field.facility, oaConfigs)}
            onDelete={isEditing ? () => remove(i) : undefined}
          />
        ))}
      </div>
      {isEditing && (
        <TextField
          select
          size="small"
          label="Add from OA config"
          value=""
          sx={{ minWidth: 220 }}
          onChange={(e) => append({ facility: e.target.value })}
        >
          {oaConfigs.length === 0 && (
            <MenuItem disabled value="">
              No OA configs
            </MenuItem>
          )}
          {oaConfigs.flatMap((cfg) => [
            <ListSubheader key={cfg.id}>{cfg.name}</ListSubheader>,
            ...(cfg.facilities || []).map((f) => (
              <MenuItem
                key={`${cfg.id}-${f}`}
                value={f}
                disabled={taken.has(f)}
              >
                {f}
              </MenuItem>
            )),
          ])}
        </TextField>
      )}
    </div>
  );
};

// A site's name is not stored. Each facility shows as "1225: TEST" - its OA
// facility ID, then the OA config that lists it - and a facility belonging to
// no OA config shows its ID alone.
const siteLabel = (
  group: FormData["groups"][number] | undefined,
  oaConfigs: OAConfigResponse[],
) => {
  const labels = (group?.facilities || [])
    .map((f) => f?.facility)
    .filter(Boolean)
    .map((facility) => facilityLabel(facility, oaConfigs));
  return labels.join(", ") || "New site";
};

const ThirdPartyConfigsDetailsPage = () => {
  const navigate = useNavigate();
  const { control, handleSubmit, register, setValue } = useForm<FormData>({
    defaultValues: {
      url: "",
      name: "",
      serviceProviderId: "",
      isInsecure: false,
      groups: [],
      extra: [],
      taxRate: 5,
      surcharge: 0,
      surchargeType: "exact",
      leaveLoopTimeoutSec: 30,
    },
  });
  let { id } = useParams();
  const {
    fields: groupFields,
    append: appendGroup,
    remove: removeGroup,
    replace: replaceGroups,
  } = useFieldArray({
    control,
    name: "groups",
  });

  const { data } = useQuery(
    ["getIntegratorConfig", id],
    () => getIntegratorConfig(id || ""),
    {
      onSuccess: (data) => {
        if (data.integratorName) {
          setIntegrator(data.integratorName);
        }
      },
    },
  );
  const [integrator, setIntegrator] = useState<string>(
    data?.integratorName || "",
  );
  const { data: oaConfigs } = useQuery(["getOAConfigs"], () => getOAConfigs());
  const { data: integrators } = useQuery(["getIntegrators"], () =>
    getIntegrators(),
  );

  const [isEditing, setIsEditing] = useState(id === "new");
  const [name, setName] = useState("");
  // Keyed by the field array's own id, not the index: removing a site shifts
  // every later index, which would move the expansion state onto its
  // neighbour.
  const [expandedRows, setExpandedRows] = useState<Record<string, boolean>>({});
  const watchedGroups = useWatch({ control, name: "groups" });

  // Sites loaded from the server arrive with a vendor location, so they start
  // collapsed; a site just added by "Add Site" has none and opens itself. An
  // explicit toggle always wins.
  const isExpanded = (id: string, index: number) =>
    expandedRows[id] ?? !watchedGroups?.[index]?.vendorLocationId;

  const { mutate } = useMutation(
    "updateIntegratorConfig",
    updateIntegratorConfig,
    {
      onSettled: () => {
        setIsEditing(false);
      },
    },
  );

  const { mutate: create } = useMutation(
    "createIntegratorConfig",
    createIntegratorConfig,
    {
      onSuccess: (_) => {
        navigate(-1);
      },
    },
  );

  const reset = () => {
    if (!data) return;
    setValue("url", data.url);
    setValue("name", data.name);
    setValue("name", data.name);
    setValue("displayName", data.displayName);
    setName(data.name);
    setValue("isInsecure", data.insecureSkipVerify);
    setValue("serviceProviderId", data.serviceProviderId);
    setValue("integratorName", data.integratorName);
    setValue("taxRate", data.taxRate);
    setValue("surcharge", data.surcharge);
    setValue("surchargeType", data.surchargeType || "exact");
    setValue("leaveLoopTimeoutSec", data.leaveLoopTimeoutSec || 30);
    replaceGroups(
      (data.groups || []).map((g) => ({
        providerId: g.providerId ? String(g.providerId) : "",
        clientId: g.clientId || "",
        vendorLocationId: g.vendorLocationId || "",
        apiKey: g.apiKey || "",
        apiSecret: g.apiSecret || "",
        leaveLoopTimeoutSec: g.leaveLoopTimeoutSec
          ? String(g.leaveLoopTimeoutSec)
          : "",
        lanes: (g.lanes || []).join(", "),
        facilities: (g.facilities || []).map((facility) => ({ facility })),
      })),
    );
    // Every site starts collapsed, so the section opens as a plain list of
    // site names.
    setExpandedRows({});

    if (data.extra) {
      const extraDataForm = buildExtraDataForForm(
        data.integratorName || "",
        data.extra,
      );

      extraDataForm.forEach((value, key) => {
        setValue(key as any, value);
      });
    }
  };

  useEffect(reset, [data]);

  const onSubmit: SubmitHandler<FormData> = (data) => {
    console.log(data);
    const groups: PlazaGroup[] = data.groups.map((g) => ({
      providerId: +g.providerId || 0,
      clientId: g.clientId,
      vendorLocationId: g.vendorLocationId,
      apiKey: g.apiKey,
      apiSecret: g.apiSecret,
      leaveLoopTimeoutSec: +g.leaveLoopTimeoutSec || undefined,
      lanes: (g.lanes || "")
        .split(",")
        .map((l) => l.trim())
        .filter(Boolean),
      facilities: (g.facilities || []).map((f) => f.facility).filter(Boolean),
    }));

    if (id == "new") {
      create({
        id: id || "",
        url: data.url,
        displayName: data.displayName,
        name: data.name,
        serviceProviderId: data.serviceProviderId,
        insecureSkipVerify: data.isInsecure,
        groups: groups,
        integratorName: integrator,
        extra: buildExtraDataForVendor(integrator, data.extra),
        surcharge: data.surcharge,
        taxRate: data.taxRate,
        surchargeType: data.surchargeType,
        leaveLoopTimeoutSec: +data.leaveLoopTimeoutSec,
      } satisfies IntegratorConfigs);
      return;
    }

    mutate({
      id: id || "",
      url: data.url,
      name: data.name,
      displayName: data.displayName,
      serviceProviderId: data.serviceProviderId,
      insecureSkipVerify: data.isInsecure,
      groups: groups,
      integratorName: integrator,
      extra: buildExtraDataForVendor(integrator, data.extra),
      surcharge: data.surcharge,
      taxRate: data.taxRate,
      surchargeType: data.surchargeType,
      leaveLoopTimeoutSec: +data.leaveLoopTimeoutSec,
    } satisfies IntegratorConfigs);
  };

  return (
    <Container className="p-16">
      <div className="flex content-between items-center justify-center mb-6">
        <Typography variant="h5" component="h2">
          {data?.displayName} Config Details
        </Typography>
        <div className="flex-1" />
        <AdminOnly>
          {id !== "new" && (
            <Button
              variant="contained"
              color="primary"
              onClick={() => {
                setIsEditing(!isEditing);
                reset();
              }}
            >
              {isEditing && "Cancel"} Edit
            </Button>
          )}
        </AdminOnly>
      </div>
      <form onSubmit={handleSubmit(onSubmit)}>
        <div>
          <div className="mb-8">
            <div>Display Name</div>
            <TextField
              fullWidth={true}
              variant="outlined"
              disabled={!isEditing}
              sx={{
                "& .MuiInputBase-input.Mui-disabled": {
                  WebkitTextFillColor: "#000000",
                },
              }}
              {...register("displayName")}
            />
          </div>
        </div>
        <div className="mb-8">
          <div>
            Name
            <NoMaxWidthTooltip
              title={`This will be identifier for SnB to use to call OA system. Example, http://localhost:8080/oa/${
                name || "{name}"
              }/AuthorizationService3rdParty`}
            >
              <InfoIcon />
            </NoMaxWidthTooltip>
          </div>
          <TextField
            fullWidth={true}
            variant="outlined"
            disabled={!isEditing}
            sx={{
              "& .MuiInputBase-input.Mui-disabled": {
                WebkitTextFillColor: "#000000",
              },
            }}
            {...register("name", {
              onChange: (e) => setName(e.target.value),
            })}
          />
        </div>
        <div>
          <div className="flex">
            <div className="mb-8 flex-1">
              <div>URL</div>
              <TextField
                fullWidth={true}
                variant="outlined"
                disabled={!isEditing}
                sx={{
                  "& .MuiInputBase-input.Mui-disabled": {
                    WebkitTextFillColor: "#000000",
                  },
                }}
                {...register("url")}
              />
            </div>
            <div className="w-8" />
            <Controller
              name="isInsecure"
              control={control}
              defaultValue={false}
              render={({ field }) => (
                <FormControlLabel
                  control={
                    <Checkbox
                      {...field}
                      checked={field.value}
                      onChange={(e) => field.onChange(e.target.checked)} // map event to boolean
                    />
                  }
                  disabled={!isEditing}
                  sx={{
                    "& .MuiTypography-root": {
                      WebkitTextFillColor: "#000000",
                    },
                  }}
                  label="Insecure endpoint"
                />
              )}
            />
          </div>
        </div>
        <div>
          <div className="mb-8">
            <div>
              Service Provider ID (Defined by 3rd party)
              <Tooltip
                className="ml-2"
                title="For any identifier 3rd party used to define OA system"
              >
                <InfoIcon />
              </Tooltip>
            </div>
            <TextField
              fullWidth={true}
              variant="outlined"
              disabled={!isEditing}
              sx={{
                "& .MuiInputBase-input.Mui-disabled": {
                  WebkitTextFillColor: "#000000",
                },
              }}
              {...register("serviceProviderId")}
            />
          </div>
        </div>
        <div className="mb-8">
          <div>
            Leave loop timeout (seconds)
            <Tooltip
              className="ml-2"
              title="After a vehicle is identified at entry, how long to wait for LEAVE_LOOP before cancelling the vendor session. Each site can override it."
            >
              <InfoIcon />
            </Tooltip>
          </div>
          <TextField
            variant="outlined"
            type="number"
            inputProps={{ min: 1 }}
            disabled={!isEditing}
            sx={{
              "& .MuiInputBase-input.Mui-disabled": {
                WebkitTextFillColor: "#000000",
              },
            }}
            {...register("leaveLoopTimeoutSec")}
          />
        </div>

        <div className="mb-8 flex-1">
          <div>Tax rate</div>
          <TextField
            fullWidth={true}
            variant="outlined"
            type={"number"}
            disabled={!isEditing}
            sx={{
              "& .MuiInputBase-input.Mui-disabled": {
                WebkitTextFillColor: "#000000",
              },
            }}
            {...register("taxRate")}
          />
        </div>
        <div className="w-8" />

        <div className="mb-8 flex-1">
          <div>Surcharge</div>
          <TextField
            fullWidth={true}
            variant="outlined"
            type={"number"}
            disabled={!isEditing}
            sx={{
              "& .MuiInputBase-input.Mui-disabled": {
                WebkitTextFillColor: "#000000",
              },
            }}
            {...register("surcharge")}
          />
        </div>
        <div className="w-8" />

        <div>
          Surcharge Type
          <Tooltip
            className="ml-2"
            title="The type of surcharge to be applied to the transaction"
          >
            <InfoIcon />
          </Tooltip>
        </div>
        <Controller
          control={control}
          name={"surchargeType"}
          render={({ field }) => {
            return (
              <RadioGroup
                {...field}
                key={data?.surchargeType}
                defaultValue={data?.surchargeType || "exact"}
                row={true}
                className="mb-8"
              >
                {["percentage", "exact"]?.map((value) => (
                  <FormControlLabel
                    disabled={!isEditing}
                    key={value}
                    value={value}
                    control={<Radio />}
                    label={value.toUpperCase()}
                    sx={{
                      "& .MuiTypography-root": {
                        WebkitTextFillColor: "#000000",
                      },
                    }}
                  />
                ))}
              </RadioGroup>
            );
          }}
        />

        {data && data?.integratorName ? (
          <RadioGroup
            defaultValue={data?.integratorName}
            className="mb-8"
            {...register(`integratorName` as const, {
              onChange: (e) => {
                setIntegrator(e.target.value);
              },
            })}
          >
            <div>
              3rd party
              <Tooltip
                className="ml-2"
                title="Which 3rd party is this configuration system is for?"
              >
                <InfoIcon />
              </Tooltip>
            </div>
            {integrators?.map((value) => (
              <FormControlLabel
                disabled={!isEditing}
                key={value}
                value={value}
                control={<Radio />}
                label={value.toUpperCase()}
                sx={{
                  "& .MuiTypography-root": {
                    WebkitTextFillColor: "#000000",
                  },
                }}
              />
            ))}
          </RadioGroup>
        ) : (
          <RadioGroup
            key={"new"}
            className="mb-8"
            {...register(`integratorName` as const, {
              onChange: (e) => {
                setIntegrator(e.target.value);
              },
            })}
          >
            <div>
              3rd party
              <Tooltip
                className="ml-2"
                title="Which 3rd party is this configuration system is for?"
              >
                <InfoIcon />
              </Tooltip>
            </div>
            {integrators?.map((value) => (
              <FormControlLabel
                disabled={!isEditing}
                key={value}
                value={value}
                control={<Radio />}
                label={value.toUpperCase()}
                sx={{
                  "& .MuiTypography-root": {
                    WebkitTextFillColor: "#000000",
                  },
                }}
              />
            ))}
          </RadioGroup>
        )}
        {integrator === "tng" && (
          <div className="mb-8">
            <div>
              Private SSH Key
              <Tooltip
                className="ml-2"
                title="TNG Use this for server legibility"
              >
                <InfoIcon />
              </Tooltip>
            </div>
            <TextField
              fullWidth={true}
              variant="outlined"
              multiline={true}
              rows={10}
              disabled={!isEditing}
              sx={{
                "& .MuiInputBase-input.Mui-disabled": {
                  WebkitTextFillColor: "#000000",
                },
                "& .MuiOutlinedInput-root": {
                  backgroundColor: isEditing ? "white" : "#d2d5d81A",
                },
              }}
              {...register("extra.0")}
            />
            <Typography>
              Please create using online tool here :&nbsp;
              <a
                target="_blank"
                href="https://cryptotools.net/rsagen"
                style={{ color: "blue" }}
              >
                https://cryptotools.net/rsagen
              </a>
              . Use 2048 key length. Please share only public key to TNG and use
              private key to generate signature.
            </Typography>
          </div>
        )}
        <div>
          <h2>Sites</h2>
          <Typography variant="body2" className="mb-4">
            One config covers every site on this server. Each site has its own
            Provider ID and Client ID, and lists the OA facilities that belong
            to it.
          </Typography>
          {groupFields.map((group, groupIndex) => (
            <div key={group.id} className="mb-6 border rounded p-4">
              <div className="flex items-center">
                <Button
                  type="button"
                  onClick={() =>
                    setExpandedRows((prev) => ({
                      ...prev,
                      [group.id]: !isExpanded(group.id, groupIndex),
                    }))
                  }
                >
                  {isExpanded(group.id, groupIndex) ? "\u25bc" : "\u25b6"}
                </Button>
                <Typography variant="subtitle1">
                  {siteLabel(watchedGroups?.[groupIndex], oaConfigs || [])}
                </Typography>
                <div className="flex-1" />
                {isEditing && (
                  <Button
                    type="button"
                    color="error"
                    onClick={() => removeGroup(groupIndex)}
                  >
                    Remove Site
                  </Button>
                )}
              </div>
              {isExpanded(group.id, groupIndex) && (
                <>
                  <div className="flex items-end pl-12 mt-4">
                    <div>
                      <div>Provider ID (For OA)</div>
                      <TextField
                        disabled={!isEditing}
                        type="number"
                        sx={{
                          "& .MuiInputBase-input.Mui-disabled": {
                            WebkitTextFillColor: "#000000",
                          },
                        }}
                        {...register(
                          `groups.${groupIndex}.providerId` as const,
                        )}
                      />
                    </div>
                    <div className="w-8" />
                    {/* Setel authenticates with the site's API key instead. */}
                    {integrator !== "setel" && (
                      <>
                        <div>
                          <div>Client ID (Defined by 3rd party)</div>
                          <TextField
                            disabled={!isEditing}
                            sx={{
                              "& .MuiInputBase-input.Mui-disabled": {
                                WebkitTextFillColor: "#000000",
                              },
                            }}
                            {...register(
                              `groups.${groupIndex}.clientId` as const,
                            )}
                          />
                        </div>
                        <div className="w-8" />
                      </>
                    )}
                    <div>
                      <div>Vendor Location ID</div>
                      <TextField
                        disabled={!isEditing}
                        sx={{
                          "& .MuiInputBase-input.Mui-disabled": {
                            WebkitTextFillColor: "#000000",
                          },
                        }}
                        {...register(
                          `groups.${groupIndex}.vendorLocationId` as const,
                        )}
                      />
                    </div>
                  </div>
                  {integrator === "setel" && (
                    <div className="pl-12">
                      <div className="mt-4">
                        <div>API Key</div>
                        <TextField
                          fullWidth={true}
                          disabled={!isEditing}
                          sx={{
                            "& .MuiInputBase-input.Mui-disabled": {
                              WebkitTextFillColor: "#000000",
                            },
                          }}
                          {...register(`groups.${groupIndex}.apiKey` as const)}
                        />
                      </div>
                      <div className="mt-4">
                        <div>API Secret</div>
                        <TextField
                          fullWidth={true}
                          disabled={!isEditing}
                          sx={{
                            "& .MuiInputBase-input.Mui-disabled": {
                              WebkitTextFillColor: "#000000",
                            },
                          }}
                          {...register(
                            `groups.${groupIndex}.apiSecret` as const,
                          )}
                        />
                      </div>
                    </div>
                  )}
                  <div className="pl-12 mt-4">
                    <div>Leave loop timeout override (seconds)</div>
                    <TextField
                      type="number"
                      inputProps={{ min: 1 }}
                      placeholder="Use config's"
                      disabled={!isEditing}
                      sx={{
                        "& .MuiInputBase-input.Mui-disabled": {
                          WebkitTextFillColor: "#000000",
                        },
                      }}
                      {...register(
                        `groups.${groupIndex}.leaveLoopTimeoutSec` as const,
                      )}
                    />
                  </div>
                  <div className="pl-12 mt-4">
                    <div>Only these entry lanes (comma-separated)</div>
                    <TextField
                      placeholder="All lanes"
                      helperText="Listed lanes are served by this site only, not by other configs at the facility. * serves every lane, !5 never serves lane 5."
                      disabled={!isEditing}
                      sx={{
                        "& .MuiInputBase-input.Mui-disabled": {
                          WebkitTextFillColor: "#000000",
                        },
                      }}
                      {...register(`groups.${groupIndex}.lanes` as const)}
                    />
                  </div>
                  <div className="pl-12">
                    <GroupFacilities
                      control={control}
                      groupIndex={groupIndex}
                      isEditing={isEditing}
                      oaConfigs={oaConfigs || []}
                    />
                  </div>
                </>
              )}
            </div>
          ))}
          {isEditing && (
            <Button
              type="button"
              onClick={() => {
                appendGroup({
                  providerId: "",
                  clientId: "",
                  vendorLocationId: "",
                  apiKey: "",
                  apiSecret: "",
                  leaveLoopTimeoutSec: "",
                  lanes: "",
                  facilities: [],
                });
              }}
            >
              Add Site
            </Button>
          )}
        </div>
        <div className="h-8" />

        {isEditing && (
          <Button
            variant="contained"
            color="primary"
            fullWidth
            type="submit"
            disabled={!integrator}
          >
            Save
          </Button>
        )}
      </form>
    </Container>
  );
};

const buildExtraDataForVendor = (
  vendor: string,
  input: any[],
): Map<string, string> => {
  const out = new Map<string, any>();
  if (vendor == "tng") {
    out.set("sshKey", input[0]);
  }
  return out;
};

const buildExtraDataForForm = (
  vendor: string,
  data: { [key: string]: any },
): Map<string, string> => {
  const out = new Map<string, any>();
  if (vendor == "tng") {
    out.set("extra.0", data["sshKey"]);
  }
  return out;
};

// noinspection RequiredAttributes
const NoMaxWidthTooltip = styled(({ className, ...props }: TooltipProps) => (
  <Tooltip {...props} classes={{ popper: className }} />
))({
  [`& .${tooltipClasses.tooltip}`]: {
    maxWidth: "none",
  },
});

export default ThirdPartyConfigsDetailsPage;
