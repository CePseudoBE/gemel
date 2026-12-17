import {
  AmbientLight, Box3, Box3Helper, Color, DirectionalLight, DoubleSide, GLTFLoader, MeshStandardMaterial, OrbitControls, PerspectiveCamera,
  Raycaster, Scene, Vector2, Vector3, WebGLRenderer,
} from "/three.js";

const fieldOfView = 45;
const clickTolerance = 5;

function forEachMaterial(object, visit) {
  for (const material of [object.material ?? []].flat()) {
    visit(material);
  }
}

function dispose(model) {
  model.traverse((object) => {
    object.geometry?.dispose();
    forEachMaterial(object, (material) => {
      Object.values(material).forEach((value) => value?.isTexture && value.dispose());
      material.dispose();
    });
  });
}

// createView draws one glTF model in container and calls pick and hover with the name of a node, or null outside of them.
// It throws in a browser without WebGL.
export function createView(container, { pick, hover }) {
  const renderer = new WebGLRenderer({ antialias: true, alpha: true });
  const scene = new Scene();
  const camera = new PerspectiveCamera(fieldOfView);
  const controls = new OrbitControls(camera, renderer.domElement);
  const sun = new DirectionalLight(0xffffff, 1.1);
  sun.position.set(1, 2, 1.5);
  scene.add(new AmbientLight(0xffffff, 2), sun);
  const faded = new MeshStandardMaterial({ color: 0x808080, transparent: true, opacity: 0.15, depthWrite: false, side: DoubleSide });
  const painted = new Map();
  let model = null;
  // meshes are {mesh, original, node}, where node is the closest one that the page knows.
  let meshes = [];
  let objectsOf = new Map();
  let nameOfObject = new Map();
  let frame = null;

  function draw() {
    frame ??= requestAnimationFrame(() => {
      frame = null;
      renderer.render(scene, camera);
    });
  }

  function clear() {
    if (model) {
      meshes.forEach(({ mesh, original }) => { mesh.material = original; });
      scene.remove(model);
      dispose(model);
    }
    select(null);
    model = null;
    meshes = [];
    draw();
  }

  async function parse(buffer) {
    const gltf = await new GLTFLoader().parseAsync(buffer, "");
    // With several scenes, three.js no longer tells which node an object comes from.
    if (gltf.scenes.length !== 1) {
      throw new Error(`the file holds ${gltf.scenes.length} scenes instead of one`);
    }
    return gltf;
  }

  function show(gltf) {
    clear();
    model = gltf.scene;
    objectsOf = new Map();
    nameOfObject = new Map();
    // three.js renames nodes, so their names come from the file.
    gltf.parser.associations.forEach((found, object) => {
      const name = gltf.parser.json.nodes?.[found?.nodes]?.name;
      if (object.isObject3D && name) {
        nameOfObject.set(object, name);
        objectsOf.set(name, [...objectsOf.get(name) ?? [], object]);
      }
    });
    model.traverse((mesh) => mesh.isMesh && meshes.push({ mesh, original: mesh.material, node: null }));
    const box = new Box3().setFromObject(model);
    if (box.isEmpty()) {
      clear();
      throw new Error("the file holds no shape");
    }
    scene.add(model);
    const center = box.getCenter(new Vector3());
    const radius = box.getSize(new Vector3()).length() / 2 || 1;
    camera.near = radius / 100;
    camera.far = radius * 100;
    resize();
    const halfHeight = fieldOfView * Math.PI / 360;
    const halfAngle = Math.min(halfHeight, Math.atan(Math.tan(halfHeight) * camera.aspect));
    camera.position.set(0.6, 0.8, 1).setLength(radius / Math.sin(halfAngle)).add(center);
    controls.target.copy(center);
    controls.update();
  }

  function setNodes(known) {
    for (const entry of meshes) {
      let object = entry.mesh;
      while (object && !known.has(nameOfObject.get(object))) {
        object = object.parent;
      }
      entry.node = object ? nameOfObject.get(object) : null;
    }
  }

  // paint colors each known node by colorOf(name) and fades the rest; without colorOf the model keeps its own materials.
  function paint(colorOf) {
    for (const entry of meshes) {
      const color = colorOf && entry.node !== null ? colorOf(entry.node) : null;
      if (color && !painted.has(color)) {
        painted.set(color, new MeshStandardMaterial({ color: new Color(color), side: DoubleSide }));
      }
      entry.mesh.material = !colorOf ? entry.original : color ? painted.get(color) : faded;
    }
    draw();
  }

  let outline = null;
  function select(name) {
    if (outline) {
      scene.remove(outline);
      outline.dispose();
      outline = null;
    }
    const objects = objectsOf.get(name) ?? [];
    if (model && objects.length > 0) {
      const box = new Box3();
      objects.forEach((object) => box.expandByObject(object));
      outline = new Box3Helper(box, new Color(getComputedStyle(container).color));
      scene.add(outline);
    }
    draw();
  }

  function resize() {
    const { clientWidth: width, clientHeight: height } = container;
    if (width === 0 || height === 0) {
      return;
    }
    renderer.setPixelRatio(Math.min(devicePixelRatio, 2));
    renderer.setSize(width, height);
    camera.aspect = width / height;
    camera.updateProjectionMatrix();
    draw();
  }

  // nodeAt looks through faded walls at what has a color.
  function nodeAt(event) {
    const bounds = renderer.domElement.getBoundingClientRect();
    const point = new Vector2((event.clientX - bounds.left) / bounds.width * 2 - 1, 1 - (event.clientY - bounds.top) / bounds.height * 2);
    const ray = new Raycaster();
    ray.setFromCamera(point, camera);
    const byMesh = new Map(meshes.map((entry) => [entry.mesh, entry]));
    const hits = ray.intersectObjects([...byMesh.keys()], false).map((hit) => byMesh.get(hit.object)).filter((entry) => entry.node !== null);
    return (hits.find((entry) => entry.mesh.material !== faded) ?? hits[0])?.node ?? null;
  }

  let pressed = null;
  let hovering = null;
  renderer.domElement.addEventListener("pointerdown", (event) => { pressed = event.button === 0 ? event : null; });
  renderer.domElement.addEventListener("pointerup", (event) => {
    if (pressed && Math.hypot(event.clientX - pressed.clientX, event.clientY - pressed.clientY) <= clickTolerance) {
      const node = nodeAt(event);
      if (node !== null) {
        pick(node);
      }
    }
    pressed = null;
  });
  renderer.domElement.addEventListener("pointermove", (event) => {
    hovering ??= requestAnimationFrame(() => {
      hovering = null;
      hover(event.buttons ? null : nodeAt(event));
    });
  });
  renderer.domElement.addEventListener("pointerleave", () => {
    cancelAnimationFrame(hovering);
    hovering = null;
    hover(null);
  });
  controls.addEventListener("change", draw);
  new ResizeObserver(resize).observe(container);
  container.replaceChildren(renderer.domElement);
  return { parse, show, clear, setNodes, paint, select };
}
